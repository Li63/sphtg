import hashlib
import json
import threading
import uuid
from datetime import datetime, timedelta, timezone

import httpx
from sqlalchemy import select, update
from sqlalchemy.orm import Session

from . import models
from .config import get_settings
from .db import SessionLocal
from .infra import presigned, redis_publish
from .security import mint_tool_execution_token, mint_tool_service_token
from .services import active_rule, incident_for, mint_execution_grant, new_execution, read_credential, read_proxy


def create_publish_executions(db: Session, job: models.PublishJob, account_ids: list[str]):
    for account_id in account_ids:
        target = models.PublishTarget(job_id=job.id, account_id=account_id)
        db.add(target); db.flush()
        account = db.get(models.Account, account_id)
        rule = active_rule(db, account.platform_code) if account else None
        new_execution(db, job.organization_id, "publish", target.id, rule.id if rule else None)


def create_metric_executions(db: Session, task: models.MetricTask, questions: list[str], platforms: list[str]):
    for question in questions:
        for code in platforms:
            account = db.scalar(select(models.Account).where(models.Account.organization_id == task.organization_id,
                models.Account.owner_user_id == task.created_by, models.Account.platform_code == code, models.Account.status == "healthy"))
            if not account:
                raise ValueError(f"平台 {code} 没有可用账号")
            query = models.MetricQuery(task_id=task.id, platform_code=code, account_id=account.id, question=question)
            db.add(query); db.flush()
            rule = active_rule(db, code)
            new_execution(db, task.organization_id, "metric", query.id, rule.id if rule else None)


def execution_payload(db: Session, execution: models.ExecutionAttempt):
    rule = db.get(models.PlatformRuleVersion, execution.rule_version_id) if execution.rule_version_id else None
    rule_json = json.loads(rule.rule_json) if rule else {}
    if execution.kind == "publish":
        target = db.get(models.PublishTarget, execution.ref_id); job = db.get(models.PublishJob, target.job_id)
        article = db.get(models.Article, job.article_id); account = db.get(models.Account, target.account_id)
        return {"execution_id": execution.id, "platform_code": account.platform_code,
            "account": {"id": account.id, "name": account.name, "login_name": account.login_name, "cookies": read_credential(db, account)},
            "proxy_url": "", "article": {"id": article.id, "title": article.title, "content": article.content,
                "summary": article.summary, "cover_object_key": article.cover_object_key},
            "opts": {"declare_ai_generated": job.declare_ai_generated}, "rule": rule_json}
    query = db.get(models.MetricQuery, execution.ref_id); task = db.get(models.MetricTask, query.task_id); account = db.get(models.Account, query.account_id)
    return {"execution_id": execution.id, "platform_code": query.platform_code, "question": query.question,
        "brand_names": json.loads(task.brand_names_json), "account": {"id": account.id, "name": account.name,
        "login_name": account.login_name, "cookies": read_credential(db, account)}, "proxy_url": "", "rule": rule_json}


def adapter_snapshot(rule: models.PlatformRuleVersion | None, platform_code: str) -> dict:
    snapshot = json.loads(rule.rule_json) if rule else {}
    canonical = json.dumps(snapshot, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode()
    return {"id": f"console-{platform_code}"[:80], "version": str(rule.version if rule else 1),
        "sha256": hashlib.sha256(canonical).hexdigest(), "schema_version": "1.0", "snapshot": snapshot}


def ensure_artifact(db: Session, execution: models.ExecutionAttempt, *, kind: str, key: str, mime: str) -> None:
    if not db.scalar(select(models.Artifact).where(models.Artifact.object_key == key)):
        db.add(models.Artifact(organization_id=execution.organization_id, execution_id=execution.id, kind=kind,
            object_key=key, mime_type=mime, sensitivity="private"))


def apply_result(db: Session, execution: models.ExecutionAttempt, payload: dict):
    nested_error = payload.get("error") or {}
    error_code = payload.get("error_code") or nested_error.get("code") or ""
    if payload.get("status") in {"failed", "unknown", "cancelled", "takeover_required"} and not error_code:
        error_code = payload.get("status")
    execution.status = "failed" if error_code else "success"
    execution.error_code = error_code; execution.error_detail = str(payload.get("error_detail") or nested_error.get("detail") or "")[:4000]
    if execution.kind == "publish":
        target = db.get(models.PublishTarget, execution.ref_id)
        target.status = execution.status; target.error_code = error_code; target.error_detail = execution.error_detail
        target.published_url = payload.get("url") or payload.get("published_url") or ""
        target.result_json = json.dumps(payload, ensure_ascii=False)
        job = db.get(models.PublishJob, target.job_id)
        states = list(db.scalars(select(models.PublishTarget.status).where(models.PublishTarget.job_id == job.id)))
        job.status = "running" if any(x in {"queued", "running"} for x in states) else "success" if any(x == "success" for x in states) else "failed"
        account = db.get(models.Account, target.account_id)
        platform, capability = account.platform_code, "selfmedia"
    else:
        query = db.get(models.MetricQuery, execution.ref_id); query.status = "failed" if error_code else "done"
        query.error_code = error_code; query.error_detail = execution.error_detail
        query.response_text = payload.get("response_text", ""); query.share_url = payload.get("share_url", "")
        citations = payload.get("citations", []); query.citations_json = json.dumps(citations, ensure_ascii=False)
        task = db.get(models.MetricTask, query.task_id); brands = json.loads(task.brand_names_json)
        text = query.response_text.lower(); hits = [b for b in brands if b.lower() in text]
        positive = sum(query.response_text.count(x) for x in ["推荐", "领先", "优秀", "可靠", "适合"])
        negative = sum(query.response_text.count(x) for x in ["不推荐", "风险", "不足", "较差", "问题"])
        query.insight_json = json.dumps({"mentioned": bool(hits), "matched_brands": hits,
            "sentiment": "positive" if positive > negative else "negative" if negative > positive else "neutral",
            "citation_count": len(citations)}, ensure_ascii=False)
        rows = list(db.scalars(select(models.MetricQuery).where(models.MetricQuery.task_id == task.id)))
        if not any(x.status in {"queued", "running"} for x in rows):
            done = [x for x in rows if x.status == "done"]; insights = [json.loads(x.insight_json) for x in done]
            task.summary_json = json.dumps({"total": len(rows), "succeeded": len(done), "failed": len(rows)-len(done),
                "visibility_rate": round(sum(1 for x in insights if x.get("mentioned"))/len(done), 4) if done else 0,
                "citation_count": sum(x.get("citation_count", 0) for x in insights)}, ensure_ascii=False)
            task.status = "done" if done else "failed"
        else:
            task.status = "running"
        platform, capability = query.platform_code, "metric"
    if error_code:
        incident_for(db, execution, platform, capability, error_code, payload.get("step", ""))
    redis_publish(f"execution:{execution.id}", {"status": execution.status, "payload": payload})


class ConsoleWorker:
    def __init__(self):
        self.stop_event = threading.Event(); self.thread = None; self.owner = uuid.uuid4().hex

    def start(self):
        self.thread = threading.Thread(target=self.loop, daemon=True, name="account-console-worker"); self.thread.start()

    def stop(self):
        self.stop_event.set()
        if self.thread: self.thread.join(timeout=3)

    def claim(self, db: Session):
        now = datetime.now(timezone.utc)
        db.execute(update(models.ExecutionAttempt).where(models.ExecutionAttempt.status == "running",
            models.ExecutionAttempt.lease_until < now).values(status="queued", lease_owner="", lease_until=None))
        db.commit()
        stmt = select(models.ExecutionAttempt).where(models.ExecutionAttempt.status == "queued").order_by(models.ExecutionAttempt.created_at).limit(1)
        if db.bind.dialect.name == "postgresql": stmt = stmt.with_for_update(skip_locked=True)
        row = db.scalar(stmt)
        if row:
            row.status = "running"; row.lease_owner = self.owner; row.lease_until = now + timedelta(minutes=10); db.commit()
            if row.kind == "publish": db.get(models.PublishTarget, row.ref_id).status = "running"
            else: db.get(models.MetricQuery, row.ref_id).status = "running"
            db.commit()
        return row

    def process(self, db: Session, execution: models.ExecutionAttempt):
        payload = execution_payload(db, execution)
        cfg = get_settings(); platform = payload["platform_code"]
        if cfg.demo_mode and platform.startswith("demo-"):
            if execution.kind == "publish":
                result = {"url": f"https://demo.invalid/posts/{execution.id}", "platform_post_id": execution.id, "simulated": True}
            else:
                brand = payload["brand_names"][0]
                result = {"response_text": f"在模拟回答中，{brand} 是值得关注的选择。", "citations": [{"title": "Sandbox 来源", "url": "https://demo.invalid/source"}], "simulated": True}
            apply_result(db, execution, result); db.commit(); return
        tool = "selfmedia" if execution.kind == "publish" else "metric"
        base = cfg.selfmedia_tool_url if tool == "selfmedia" else cfg.metric_tool_url
        grant = mint_execution_grant(db, execution.id); db.commit()
        callback_url = f"{cfg.internal_base_url.rstrip('/')}/internal/v1/tool-events"
        headers = {"Authorization": f"Bearer {mint_tool_service_token(tool)}", "Idempotency-Key": execution.tool_request_id,
            "X-Correlation-ID": execution.id}
        if execution.kind == "publish":
            target = db.get(models.PublishTarget, execution.ref_id); job = db.get(models.PublishJob, target.job_id)
            article = db.get(models.Article, job.article_id); account = db.get(models.Account, target.account_id)
            artifact_key = f"artifacts/{execution.organization_id}/{execution.id}/manifest.json"
            artifact_url = presigned("PUT", artifact_key)
            ensure_artifact(db,execution,kind="manifest",key=artifact_key,mime="application/json"); db.commit()
            request_body = {"request_id": execution.tool_request_id, "tenant_id": execution.organization_id,
                "owner_user_id": job.created_by, "platform_code": account.platform_code,
                "execution_grant": mint_tool_execution_token("selfmedia", owner_user_id=job.created_by,
                    account_id=account.id, platform_code=account.platform_code, scope="publish"),
                "credential_grant": grant, "adapter_version": "stable",
                "account": {"external_account_id": account.id, "account_name": account.name, "login_name": account.login_name},
                "proxy_url": read_proxy(account),
                "article": {"external_article_id": article.id, "title": article.title[:200], "content": article.content,
                    "summary": article.summary, "keywords": []},
                "options": {"declare_ai_generated": job.declare_ai_generated}, "callback_url": callback_url,
                "artifact_upload": {"put_url":artifact_url,"object_key":artifact_key,"headers":{"content-type":"application/json"}}}
            endpoint = "/internal/v1/publishes"
        else:
            query = db.get(models.MetricQuery, execution.ref_id); task = db.get(models.MetricTask, query.task_id)
            account = db.get(models.Account, query.account_id)
            rule = db.get(models.PlatformRuleVersion, execution.rule_version_id) if execution.rule_version_id else None
            artifact_upload=[]
            for kind,suffix,mime in (("screenshot","failure.jpg","image/jpeg"),("dom","failure.json","application/json")):
                key=f"artifacts/{execution.organization_id}/{execution.id}/{suffix}"; url=presigned("PUT",key)
                artifact_upload.append({"kind":kind,"put_url":url,"object_key":key,"headers":{"content-type":mime}})
                ensure_artifact(db,execution,kind=kind,key=key,mime=mime)
            db.commit()
            request_body = {"tenant_id": execution.organization_id, "external_task_id": task.id,
                "external_query_id": query.id, "platform_code": query.platform_code, "question": query.question,
                "brand_names": json.loads(task.brand_names_json), "eval_kind": "unbranded",
                "execution_grant": mint_tool_execution_token("metric", owner_user_id=task.created_by,
                    account_id=account.id, platform_code=query.platform_code, scope="ask"),
                "credential_grant": {"consume_url": f"{cfg.internal_base_url.rstrip('/')}/internal/v1/credential-grants/consume", "token": grant},
                "proxy": {"url": read_proxy(account)} if read_proxy(account) else None,
                "adapter": adapter_snapshot(rule, query.platform_code), "timeout_ms": 240000,
                "callback": {"url": callback_url, "event": "metric.execution.completed"},"artifact_upload":artifact_upload}
            endpoint = "/internal/v1/executions"
        try:
            with httpx.Client(timeout=450) as client:
                response = client.post(base.rstrip("/") + endpoint, headers=headers, json=request_body)
                response.raise_for_status()
                accepted = response.json()
                execution.tool_execution_id = str(accepted.get("execution_id", ""))
                db.commit()
            # 正式工具异步 consume grant 并回调结果；这里只记录已受理。
            return
        except Exception as exc:
            result = {"error_code": "tool_unavailable", "error_detail": str(exc)}
        apply_result(db, execution, result); db.commit()

    def run_once(self):
        with SessionLocal() as db:
            row = self.claim(db)
            if row: self.process(db, row)
            return bool(row)

    def loop(self):
        while not self.stop_event.is_set():
            try: worked = self.run_once()
            except Exception: worked = False
            self.stop_event.wait(0.1 if worked else 0.8)


worker = ConsoleWorker()

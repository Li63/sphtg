#!/usr/bin/env python3
"""Codex lifecycle guard for the geo_system repository."""

from __future__ import annotations

import hashlib
import json
import os
import re
import shlex
import subprocess
import sys
from pathlib import Path


def git(cwd: Path, *args: str) -> str:
    return subprocess.check_output(["git", "-C", str(cwd), *args], text=True, stderr=subprocess.DEVNULL).strip()


def context(cwd: Path) -> tuple[Path, Path, Path] | None:
    try:
        root = Path(git(cwd, "rev-parse", "--show-toplevel")).resolve()
        common = Path(git(cwd, "rev-parse", "--path-format=absolute", "--git-common-dir")).resolve()
        lines = git(cwd, "worktree", "list", "--porcelain").splitlines()
        primary = Path(next(line[9:] for line in lines if line.startswith("worktree "))).resolve()
        return root, common, primary
    except (OSError, StopIteration, subprocess.CalledProcessError):
        return None


def configured_common() -> Path | None:
    config_path = Path(os.environ.get("CODEX_HOME", str(Path.home() / ".codex"))) / "geo-system-guard.json"
    try:
        return Path(json.loads(config_path.read_text())["common_dir"]).resolve()
    except (OSError, ValueError, KeyError):
        return None


def key(value: str) -> str:
    return hashlib.sha256(value.encode()).hexdigest()[:24]


def session_lock(common: Path, root: Path) -> Path:
    return common / "codex-guard-sessions" / f"{key(str(root))}.json"


def deny(reason: str) -> None:
    print(json.dumps({"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason}}))


def command_is_readonly(command: str) -> bool:
    if re.search(r"[;|<>`]|\$\(|\n", command):
        return False
    try:
        words = shlex.split(command)
    except ValueError:
        return False
    if not words:
        return True
    if any(word.startswith(("-delete", "-exec", "-execdir", "-i", "--in-place", "--output", "--delete", "--force", "--pre", "--replace")) for word in words[1:]):
        return False
    first = Path(words[0]).name
    if first in {"pwd", "ls", "rg", "grep", "find", "sed", "head", "tail", "wc", "stat", "du", "df", "ps", "lsof", "date", "which", "command", "true", "false"}:
        return True
    if first == "colima":
        return words[1:] == ["status"]
    if first == "uv":
        return words[1:] == ["cache", "dir"]
    if first == "git":
        args = words[1:]
        while args and args[0] in {"-C", "--git-dir", "--work-tree"}:
            args = args[2:]
        if not args:
            return False
        if args[0] == "worktree":
            return len(args) > 1 and args[1] in {"list", "prune"} and (args[1] != "prune" or "-n" in args or "--dry-run" in args)
        if args[0] == "branch":
            return len(args) == 1 or args[1] in {"--show-current", "--list", "-a", "-r", "-v", "-vv"}
        if args[0] == "remote":
            return len(args) == 1 or args[1] == "-v"
        if args[0] == "tag":
            return len(args) == 1 or args[1] in {"--list", "-l"}
        if args[0] == "fsck":
            return all(arg in {"--connectivity-only", "--no-reflogs", "--full", "--no-progress"} for arg in args[1:])
        return args[0] in {"status", "diff", "log", "show", "rev-parse", "ls-files", "ls-tree", "count-objects"} and "-d" not in args and "-D" not in args
    if first == "docker":
        return docker_allowed(words)[0]
    if first == "go":
        return len(words) > 1 and (words[1] in {"test", "vet"} or words[1] == "env" and not any(arg in {"-w", "-u"} for arg in words[2:]))
    if first in {"npm", "pnpm", "yarn"}:
        return len(words) > 1 and words[1] in {"test", "run"} and (words[1] != "run" or len(words) > 2 and words[2] in {"build", "typecheck", "lint", "test"})
    if first == "pytest":
        return True
    if first in {"python", "python3"}:
        return len(words) > 1 and words[1] == "contracts/audit_boundaries.py"
    return False


def command_is_explicit_write(command: str) -> bool:
    """Only definite writes should trigger automatic worktree creation."""
    try:
        words = shlex.split(command)
    except ValueError:
        return False
    if not words:
        return False
    first = Path(words[0]).name
    if first in {"touch", "rm", "rmdir", "mkdir", "mv", "cp", "install", "tee", "truncate", "chmod", "chown"}:
        return True
    if first == "git" and len(words) > 1 and words[1] in {"add", "commit", "merge", "cherry-pick", "rebase", "reset", "clean", "worktree"}:
        return True
    return bool(re.search(r"(?:^|\s)(?:>|>>|1>|2>)(?!\s*/dev/null)", command))


def owned_monitor_command(command: str, common: Path, primary: Path, session_id: str) -> bool:
    """Allow the fixed monitor entrypoint from a hook reporting the primary cwd."""
    if not session_id:
        return False
    try:
        words = shlex.split(command)
    except ValueError:
        return False
    if len(words) != 2 or words[0] != "python3":
        return False
    script_name = words[1]
    if command != f"python3 {script_name}" or not re.fullmatch(r"/[A-Za-z0-9_./-]+", script_name):
        return False
    script = Path(script_name)
    target = context(script.parent)
    if target is None:
        return False
    root, target_common, target_primary = target
    if (root == primary or target_common != common or target_primary != primary
            or script != root / "scripts" / "monitor_online_publishing.py"
            or not script.is_file() or script.resolve() != script):
        return False
    try:
        lock = json.loads(session_lock(common, root).read_text())
    except (OSError, ValueError):
        return False
    return lock.get("session_id") == session_id and lock.get("worktree") == str(root)


def docker_allowed(words: list[str]) -> tuple[bool, str]:
    args = words[1:]
    if not args:
        return False, "Docker 命令缺少子命令"
    if args[0] in {"ps", "stats", "info", "version", "images"}:
        return True, ""
    if args[:2] == ["system", "df"]:
        return True, ""
    if args[0] == "compose":
        safe = {"config", "ps", "logs", "top", "images", "events", "port", "ls", "version"}
        verbs = {"up", "down", "start", "stop", "restart", "build", "run", "pull", "rm", "create", "kill", "pause", "unpause"}
        if any(arg in verbs for arg in args[1:]):
            return False, "状态型 Compose 必须通过 scripts/dev-runtime.sh compose 执行"
        if any(arg in safe for arg in args[1:]):
            return True, ""
        return False, "无法确认 Compose 命令只读，请使用 scripts/dev-runtime.sh"
    if args[0] == "run" and "--rm" in args and "-d" not in args and "--detach" not in args:
        return True, ""
    if args[0] == "build" or args[:2] == ["buildx", "build"] or args[0] == "run":
        return False, "重型 Docker 操作必须通过 scripts/dev-runtime.sh exclusive 执行"
    if args[0] in {"system", "volume", "image", "container", "builder"} and "prune" in args:
        return False, "Docker 清理需要人工在独立终端审查目标，Codex 会话中禁止执行"
    return False, "Docker 状态变更必须通过 scripts/dev-runtime.sh 执行"


def acquire_session_lock(common: Path, root: Path, session_id: str) -> str | None:
    if not session_id:
        return "缺少 session_id，无法安全取得工作树写锁"
    path = session_lock(common, root)
    path.parent.mkdir(parents=True, exist_ok=True)
    payload = {"session_id": session_id, "worktree": str(root)}
    try:
        with path.open("x") as stream:
            json.dump(payload, stream)
        return None
    except FileExistsError:
        try:
            owner = json.loads(path.read_text()).get("session_id")
        except (OSError, ValueError):
            return f"工作树锁损坏：{path}；运行 scripts/codex-guards.sh release-stale"
        if owner == session_id:
            return None
        return f"工作树已由会话 {owner} 持有；请使用另一个 worktree。异常锁需显式运行 scripts/codex-guards.sh release-stale"


def main_checkout_target(primary: Path, common: Path, session_id: str) -> str:
    if not session_id:
        return "缺少 session_id；请在 Codex 中创建托管 worktree 后继续"
    target_record = common / "codex-guard-targets" / f"{key(session_id)}.json"
    target_record.parent.mkdir(parents=True, exist_ok=True)
    try:
        with target_record.open("x") as stream:
            json.dump({"status": "preparing", "session_id": session_id}, stream)
    except FileExistsError:
        try:
            record = json.loads(target_record.read_text())
            if record.get("status") == "preparing":
                return "此会话的隔离 worktree 正在创建；请稍后重试原操作"
            target = record["worktree"]
            return f"主 checkout 禁止写入。隔离 worktree 已创建：{target}。后续工具调用请使用该路径为 workdir。"
        except (OSError, ValueError, KeyError):
            return f"目标记录损坏：{target_record}；请检查后再创建工作树"
    if git(primary, "status", "--porcelain"):
        target_record.unlink(missing_ok=True)
        return "主 checkout 有未提交改动；请先处理这些改动，再创建隔离 worktree"
    slug = f"task-{key(session_id)[:8]}"
    try:
        parent = primary.parent / ".geo_system-worktrees"
        parent.mkdir(parents=True, exist_ok=True)
        target = parent / slug
        branch = f"codex/{slug}"
        if target.exists() or subprocess.run(["git", "-C", str(primary), "show-ref", "--verify", "--quiet", f"refs/heads/{branch}"]).returncode == 0:
            from datetime import datetime
            suffix = datetime.now().strftime("%Y%m%d-%H%M%S") + f"-{os.getpid()}"
            target = parent / f"{slug}-{suffix}"
            branch += f"-{suffix}"
        subprocess.run(["git", "-C", str(primary), "worktree", "add", "-b", branch, str(target), "master"], check=True, capture_output=True, text=True)
        target_record.write_text(json.dumps({"status": "ready", "worktree": str(target), "session_id": session_id}))
        return f"主 checkout 禁止写入。已创建隔离 worktree：{target}。本次写操作未执行；请把后续工具调用的 workdir 设为该路径后重试。"
    except (OSError, subprocess.CalledProcessError) as exc:
        target_record.unlink(missing_ok=True)
        return f"主 checkout 禁止写入；自动创建 worktree 失败：{exc}。请使用 Codex 托管 worktree 或 scripts/new-task-worktree.sh <slug>。"


def run(event: dict) -> None:
    kind = event.get("hook_event_name")
    tool = event.get("tool_name", "")
    tool_input = event.get("tool_input") or {}
    session_cwd = Path(event.get("cwd") or os.getcwd()).resolve()
    cwd = session_cwd
    if kind == "PreToolUse" and tool == "Bash" and isinstance(tool_input, dict):
        requested_cwd = tool_input.get("workdir") or tool_input.get("cwd")
        if requested_cwd:
            cwd = Path(requested_cwd).resolve()
    ctx = context(cwd)
    if ctx is None:
        return
    root, common, primary = ctx
    configured = configured_common()
    if configured is None or configured != common:
        return
    session_id = event.get("session_id", "")
    if kind == "SessionStart":
        branch = git(root, "branch", "--show-current") or f"detached {git(root, 'rev-parse', '--short', 'HEAD')}"
        lock = common / "codex-runtime-lock" / "owner.json"
        runtime = "未登记（可能存在先前启动的容器）"
        if lock.exists():
            try:
                owner = json.loads(lock.read_text())
                runtime = f"{owner.get('kind')} {owner.get('target')} owner={owner.get('worktree')}"
            except (OSError, ValueError):
                runtime = "锁状态损坏，需检查"
        role = "主 checkout：写任务应先创建托管 worktree；首次写入会自动创建 CLI worktree 并阻断原操作" if root == primary else "隔离 worktree：首次写入将取得会话锁"
        print(json.dumps({"hookSpecificOutput": {"hookEventName": "SessionStart", "additionalContext": f"geo_system: {role}; cwd={root}; branch={branch}; common={common}; runtime={runtime}"}}))
        return
    if kind == "SessionEnd":
        locks = common / "codex-guard-sessions"
        for path in locks.glob("*.json") if locks.exists() else []:
            try:
                if json.loads(path.read_text()).get("session_id") == session_id:
                    path.unlink()
            except (OSError, ValueError):
                pass
        return
    if kind != "PreToolUse":
        return
    command = tool_input.get("command", tool_input.get("cmd", "")) if isinstance(tool_input, dict) else ""
    if tool == "Bash":
        if not isinstance(command, str):
            deny("无法解析命令，写入保护拒绝执行")
            return
        try:
            words = shlex.split(command)
        except ValueError:
            deny("无法解析 shell 命令，写入保护拒绝执行")
            return
        runtime_wrapper = any(Path(word).name in {"dev-runtime.sh", "dev_runtime.py"} for word in words[:2])
        if not command_is_readonly(command) and not runtime_wrapper:
            for index, word in enumerate(words):
                if Path(word).name in {"docker", "docker-compose"}:
                    docker_words = words[index:] if Path(word).name == "docker" else ["docker", "compose", *words[index + 1:]]
                    allowed, reason = docker_allowed(docker_words)
                    if not allowed:
                        deny(reason)
                        return
                if re.search(r"\bdocker(?:-compose)?\s+(?:compose\s+)?(?:up|down|start|stop|restart|build|run|pull|rm|prune)\b", word):
                    deny("嵌套 Docker 状态变更必须通过 scripts/dev-runtime.sh 执行")
                    return
            if any("release-mac.sh" in word or "docker/pack.sh" in word for word in words):
                deny("Docker 发布脚本必须通过 scripts/dev-runtime.sh exclusive 执行")
                return
        # The wrapper owns the runtime lock. It is still a worktree write for session ownership.
        readonly = command_is_readonly(command)
        if root == primary and not readonly:
            if owned_monitor_command(command, common, primary, session_id):
                return
            if runtime_wrapper:
                return
            if re.fullmatch(r"(?:bash\s+)?scripts/new-task-worktree\.sh\s+[A-Za-z0-9][A-Za-z0-9._-]*", command.strip()) or re.fullmatch(r"git\s+merge\s+--ff-only(?:\s+\S+)?", command.strip()):
                return
            if command_is_explicit_write(command):
                deny(main_checkout_target(primary, common, session_id))
            else:
                deny("无法确认命令只读；请在隔离 worktree 中运行或使用明确的只读命令")
            return
        if not readonly:
            error = acquire_session_lock(common, root, session_id)
            if error:
                deny(error)
        return
    if tool == "apply_patch" or tool in {"Edit", "Write"}:
        if not isinstance(command, str) or not command:
            deny("无法解析文件编辑目标，拒绝执行")
            return
        files = re.findall(r"^\*\*\* (?:Add|Update|Delete) File: (.+)$", command, flags=re.MULTILINE)
        if not files:
            deny("无法解析 patch 文件目标，拒绝执行")
            return
        targets = [(Path(item) if Path(item).is_absolute() else session_cwd / item).resolve() for item in files]
        def existing_parent(path: Path) -> Path:
            current = path.parent
            while not current.exists() and current != current.parent:
                current = current.parent
            return current

        target_contexts = [context(existing_parent(target)) for target in targets]
        target_roots = {item[0] if item and item[1] == common else None for item in target_contexts}
        if len(target_roots) != 1 or None in target_roots:
            deny("单次 patch 必须只修改一个 geo_system worktree")
            return
        target_root = next(iter(target_roots))
        if root != primary and target_root != root:
            deny("patch 目标工作树与会话工作树不一致")
            return
        if target_root == primary:
            deny(main_checkout_target(primary, common, session_id))
            return
        error = acquire_session_lock(common, target_root, session_id)
        if error:
            deny(error)


if __name__ == "__main__":
    try:
        event = json.load(sys.stdin)
        if not isinstance(event, dict) or event.get("hook_event_name") != (sys.argv[1] if len(sys.argv) > 1 else None):
            raise ValueError("hook event name mismatch")
        run(event)
    except Exception as exc:  # A failed guard must not authorize a write.
        if len(sys.argv) > 1 and sys.argv[1] == "PreToolUse":
            deny(f"hook 输入无效，拒绝可能的写操作：{exc}")
        else:
            print(json.dumps({"systemMessage": f"geo_system guard 输入错误：{exc}"}))

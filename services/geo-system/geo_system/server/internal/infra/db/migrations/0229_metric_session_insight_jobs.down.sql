DROP TABLE metric_query_insight_jobs;
ALTER TABLE platform_accounts
  DROP COLUMN metric_refresh_revision,
  DROP COLUMN manual_credential_updated_at;

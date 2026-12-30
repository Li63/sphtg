ALTER TABLE publish_records
  ADD COLUMN page_rules_version VARCHAR(32) NOT NULL DEFAULT '' AFTER executor_revision,
  ADD COLUMN account_subject_hash CHAR(64) NOT NULL DEFAULT '' AFTER page_rules_version;

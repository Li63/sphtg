-- Roll back 0199 desktop-login schema objects.
DROP TABLE IF EXISTS `desktop_login_sessions`;
DROP TABLE IF EXISTS `desktop_devices`;

ALTER TABLE `metric_login_sessions`
  DROP COLUMN `expected_credential_version`;

ALTER TABLE `selfmedia_login_sessions`
  DROP COLUMN `expected_credential_version`;

ALTER TABLE `platform_accounts`
  DROP COLUMN `bundle_schema_version`,
  DROP COLUMN `platform_subject_hash`,
  DROP COLUMN `credential_version`;

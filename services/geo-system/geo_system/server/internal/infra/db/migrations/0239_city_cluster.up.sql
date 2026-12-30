ALTER TABLE custom_site_configs
  ADD COLUMN cluster_environment VARCHAR(12) NOT NULL DEFAULT '',
  ADD COLUMN cluster_sites JSON NULL;

CREATE TABLE geo_cluster_dispatches (
  tenant_id BIGINT NOT NULL,
  article_id BIGINT NOT NULL,
  environment VARCHAR(12) NOT NULL,
  record_id BIGINT NOT NULL,
  endpoint VARCHAR(500) NOT NULL,
  preferred JSON NULL,
  instance VARCHAR(80) NOT NULL DEFAULT '',
  city_code VARCHAR(20) NOT NULL DEFAULT '',
  industry VARCHAR(64) NOT NULL DEFAULT '',
  job_id BIGINT NOT NULL DEFAULT 0,
  site_key VARCHAR(150) NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, article_id, environment),
  UNIQUE KEY uk_cluster_record(record_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

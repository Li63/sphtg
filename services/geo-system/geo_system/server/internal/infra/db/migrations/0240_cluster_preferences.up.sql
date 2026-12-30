CREATE TABLE geo_cluster_preferences (
  tenant_id BIGINT NOT NULL PRIMARY KEY,
  category_id BIGINT NOT NULL DEFAULT 0,
  sites JSON NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

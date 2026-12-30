DROP INDEX idx_geo_checkups_vis_task ON geo_checkups;

ALTER TABLE geo_checkups
    DROP COLUMN visibility_task_id,
    DROP COLUMN keyword_count,
    DROP COLUMN industry_analysis,
    DROP COLUMN search_patterns,
    DROP COLUMN report_json,
    DROP COLUMN report_status,
    DROP COLUMN report_error,
    DROP COLUMN report_at;

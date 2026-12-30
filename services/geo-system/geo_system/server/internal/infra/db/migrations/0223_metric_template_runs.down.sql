DROP TABLE IF EXISTS metric_template_run_word_coverage;
ALTER TABLE metric_tasks DROP KEY uk_metric_tasks_template_run, DROP COLUMN template_run_id;
DROP TABLE IF EXISTS metric_template_runs;

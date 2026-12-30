DROP TABLE IF EXISTS `prompt_template_categories`;
-- category='article' 的历史归一不回滚:该值本无业务语义,回填反而制造脏数据。

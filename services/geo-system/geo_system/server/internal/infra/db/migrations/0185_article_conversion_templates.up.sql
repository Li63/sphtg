ALTER TABLE `article_short_video_scripts`
  ADD COLUMN `template_key` VARCHAR(50) NOT NULL DEFAULT 'short_video_qa' COMMENT '固定转换模板编码' AFTER `article_id`,
  ADD COLUMN `template_name` VARCHAR(120) NOT NULL DEFAULT '问答解析型短视频文案' COMMENT '生成时模板名称快照' AFTER `template_key`,
  ADD COLUMN `content_type` VARCHAR(30) NOT NULL DEFAULT 'short_video' COMMENT 'short_video/xiaohongshu' AFTER `template_name`;

UPDATE `article_short_video_scripts`
SET `template_key` = 'short_video_qa',
    `template_name` = '问答解析型短视频文案',
    `content_type` = 'short_video'
WHERE `template_key` = '' OR `template_name` = '' OR `content_type` = '';

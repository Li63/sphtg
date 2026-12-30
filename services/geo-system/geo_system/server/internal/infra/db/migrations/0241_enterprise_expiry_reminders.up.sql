-- One immutable set of parts per Beijing calendar day. Clear content after delivery.
CREATE TABLE enterprise_expiry_reminders (
  reminder_day DATE NOT NULL,
  part_no INT UNSIGNED NOT NULL,
  content TEXT NOT NULL,
  status VARCHAR(16) NOT NULL,
  attempts INT UNSIGNED NOT NULL DEFAULT 0,
  last_error VARCHAR(160) NOT NULL DEFAULT '',
  updated_at TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (reminder_day, part_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

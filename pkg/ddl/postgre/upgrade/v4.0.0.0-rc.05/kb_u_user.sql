ALTER TABLE kb_u_user ADD password_modify_history TEXT NULL;

ALTER TABLE kb_u_user ADD password_lock_time TIMESTAMP NULL;

ALTER TABLE kb_u_user ADD password_lock_count INT NULL;
CREATE TABLE
  IF NOT EXISTS kb_u_key_secret (
    id varchar(36) NOT NULL,
    kb_user_id varchar(36) NOT NULL,
    user_source varchar(42) NOT NULL,
    secret varchar(128) NOT NULL,
    description TEXT NOT NULL,
    status varchar(30) NOT NULL,
    expiry_date DATE,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    update_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    resource_version BIGINT DEFAULT 0,
    CONSTRAINT kb_u_key_secret_PK PRIMARY KEY (id)
  );
CREATE TABLE IF NOT EXISTS kb_license (
  id varchar(36) NOT NULL,
  name varchar(128) NOT NULL,
  content TEXT NOT NULL,
  sign_data TEXT NOT NULL,
  valid_until Date NOT NULL,
  create_time TIMESTAMP DEFAULT current_timestamp NOT NULL,
  update_time TIMESTAMP DEFAULT current_timestamp NOT NULL,
  resource_version BIGINT DEFAULT 0,
  CONSTRAINT kb_license_PK PRIMARY KEY(id),
  CONSTRAINT kb_license_name_UN UNIQUE (name)
);

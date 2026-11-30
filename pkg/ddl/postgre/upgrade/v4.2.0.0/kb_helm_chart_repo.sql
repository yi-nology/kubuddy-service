-- PostgreSQL DDL: kb_helm_chart_repo 表
-- 用于存储 Helm Chart 仓库配置

CREATE TABLE IF NOT EXISTS kb_helm_chart_repo (
  id                       varchar(36)  NOT NULL,
  name                     varchar(128) NOT NULL,
  url                      varchar(512) NOT NULL,
  username                 varchar(128) NULL,
  password                 varchar(256) NULL,
  insecure_skip_tls_verify SMALLINT     DEFAULT 0,
  pass_credentials_all     SMALLINT     DEFAULT 0,
  status                   varchar(36)  DEFAULT 'pending',
  last_update_time         TIMESTAMP(3) DEFAULT CURRENT_TIMESTAMP,
  last_error               TEXT         NULL,
  chart_count              INT          DEFAULT 0,
  create_time              TIMESTAMP(3) DEFAULT CURRENT_TIMESTAMP NOT NULL,
  resource_version         BIGINT       DEFAULT 0,
  CONSTRAINT kb_helm_chart_repo_PK PRIMARY KEY (id),
  CONSTRAINT kb_helm_chart_repo_UN UNIQUE (name)
);
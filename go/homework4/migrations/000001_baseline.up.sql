-- 000001 baseline：精确复刻迭代 0 AutoMigrate 建出的 users / posts
-- 全部 IF NOT EXISTS：已有开发库原地接管，不重复建表

CREATE TABLE IF NOT EXISTS users (
  id            bigserial PRIMARY KEY,
  username      varchar(50) NOT NULL,
  email         varchar(255) NOT NULL,
  password      varchar(60) NOT NULL,
  created_at    timestamptz,
  updated_at    timestamptz,
  token_version bigint NOT NULL DEFAULT 0
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_username ON users (username);
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email ON users (email);

CREATE TABLE IF NOT EXISTS posts (
  id         bigserial PRIMARY KEY,
  title      varchar(200) NOT NULL,
  content    text NOT NULL,
  user_id    bigint NOT NULL,
  created_at timestamptz,
  updated_at timestamptz,
  CONSTRAINT fk_posts_user FOREIGN KEY (user_id) REFERENCES users (id)
);

CREATE INDEX IF NOT EXISTS idx_posts_user_id ON posts (user_id);

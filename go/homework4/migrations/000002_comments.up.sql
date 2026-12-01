-- 000002 comments：评论表，为迭代 1 评论功能新增
-- post_id 外键级联删除：迭代 1 文章仍是硬删除，删除文章时评论跟着删

CREATE TABLE IF NOT EXISTS comments (
  id         bigserial PRIMARY KEY,
  post_id    bigint NOT NULL REFERENCES posts (id) ON DELETE CASCADE,
  user_id    bigint NOT NULL REFERENCES users (id),
  content    text NOT NULL,
  status     varchar(20) NOT NULL DEFAULT 'pending',
  deleted_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT comments_content_check CHECK (char_length(content) BETWEEN 1 AND 1000),
  CONSTRAINT comments_status_check  CHECK (status IN ('pending', 'approved', 'rejected'))
);

CREATE INDEX IF NOT EXISTS idx_comments_post_id    ON comments (post_id);
CREATE INDEX IF NOT EXISTS idx_comments_user_id    ON comments (user_id);
CREATE INDEX IF NOT EXISTS idx_comments_status     ON comments (status);
CREATE INDEX IF NOT EXISTS idx_comments_deleted_at ON comments (deleted_at);

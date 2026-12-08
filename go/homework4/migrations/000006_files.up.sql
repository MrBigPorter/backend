-- 1. 文件元数据
CREATE TABLE files (
  id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  user_id        bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  purpose        varchar(20)  NOT NULL,              -- avatar | attachment
  status         varchar(20)  NOT NULL DEFAULT 'pending',

  incoming_key   text NOT NULL,                      -- incoming/{userID}/{fileID}
  final_bucket   varchar(63) NOT NULL,               -- 公开桶或私有桶
  final_key      text NOT NULL,                      -- avatars/... 或 files/...

  original_name  varchar(255) NOT NULL,              -- 仅展示，不进 key
  content_type   varchar(127) NOT NULL,
  size_bytes     bigint NOT NULL,
  width          integer,
  height         integer,
  etag           text,
  error_code     varchar(40),

  expires_at     timestamptz,                        -- 仅 pending
  attached_at    timestamptz,                       
  completed_at   timestamptz,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  deleted_at     timestamptz,

  CONSTRAINT files_purpose_check CHECK (purpose IN ('avatar','attachment')),
  CONSTRAINT files_status_check  CHECK (status IN ('pending','ready','rejected','deleted')),
  CONSTRAINT files_size_check    CHECK (size_bytes > 0),
  CONSTRAINT files_keys_distinct CHECK (incoming_key <> final_key),
  CONSTRAINT files_incoming_key_uidx UNIQUE (incoming_key),
  CONSTRAINT files_final_key_uidx    UNIQUE (final_key)
);

CREATE INDEX idx_files_user_status_created
  ON files (user_id, status, created_at DESC, id DESC);
CREATE INDEX idx_files_user_purpose_status
  ON files (user_id, purpose, status);
CREATE INDEX idx_files_pending_expires
  ON files (expires_at) WHERE status = 'pending';
CREATE INDEX idx_files_attached
  ON files (attached_at) WHERE attached_at IS NOT NULL;


-- 2. 视频转码任务（一行对应一个文件）
CREATE TABLE video_transcodes (
  id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  file_id        bigint NOT NULL UNIQUE REFERENCES files(id) ON DELETE CASCADE,
  status         varchar(20) NOT NULL DEFAULT 'queued',

  attempts       integer NOT NULL DEFAULT 0,
  max_attempts   integer NOT NULL DEFAULT 3,
  next_run_at    timestamptz NOT NULL DEFAULT now(),
  locked_at      timestamptz,
  worker_id      text,

  hls_prefix     text,
  playlist_key   text,
  duration_ms    bigint,
  width          integer,
  height         integer,
  output_bytes   bigint,
  error_code     varchar(40),
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now(),

  CONSTRAINT video_transcodes_status_check
    CHECK (status IN ('queued','processing','ready','failed')),
  CONSTRAINT video_transcodes_attempts_check
    CHECK (attempts >= 0 AND attempts <= max_attempts)
);

CREATE INDEX idx_video_transcodes_status_updated
  ON video_transcodes (status, updated_at);
CREATE INDEX idx_video_transcodes_locked
  ON video_transcodes (locked_at) WHERE status = 'processing';

-- 3. 事务性发件箱（转码、邮件、后续事件共用）
CREATE TABLE outbox (
  id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  topic          text NOT NULL,
  partition_key  text NOT NULL,          -- file_id / user_id
  payload        jsonb NOT NULL,         -- 只放业务键
  available_at   timestamptz NOT NULL DEFAULT now(),
  published_at   timestamptz,
  attempts       integer NOT NULL DEFAULT 0,
  last_error     text,
  created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_outbox_pending
  ON outbox (available_at, id) WHERE published_at IS NULL;

CREATE INDEX idx_outbox_published ON outbox (published_at, id) WHERE published_at IS NOT NULL;

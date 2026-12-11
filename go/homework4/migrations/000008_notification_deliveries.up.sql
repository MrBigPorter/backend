 CREATE TABLE notification_deliveries (
    id   bigserial  PRIMARY KEY,
    event_id text NOT NULL UNIQUE,
    event_type varchar(40)  NOT NULL,
    user_id  bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    recipient_email varchar(255) NOT NULL,
    template_data  jsonb NOT NULL DEFAULT '{}',
    status varchar(20) NOT NULL DEFAULT 'pending',
    attempts int NOT NULL DEFAULT 0,
    max_attempts  int NOT NULL DEFAULT 4,
    next_run_at timestamptz NOT NULL DEFAULT now(),
    locked_at timestamptz,
     worker_id        text,
     last_error       text,
    sent_at          timestamptz,
     created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),

      CONSTRAINT notification_deliveries_status_check
        CHECK (status IN ('pending', 'processing', 'sent', 'failed'))
);

 CREATE INDEX idx_notification_deliveries_claim ON notification_deliveries (next_run_at, id)
  WHERE status = 'pending';

  CREATE INDEX idx_notification_deliveries_stale ON notification_deliveries (locked_at)
    WHERE status = 'processing';

 CREATE INDEX idx_notification_deliveries_user
    ON notification_deliveries (user_id, created_at DESC, id DESC);

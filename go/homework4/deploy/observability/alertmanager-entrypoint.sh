#!/bin/sh
# 官方 Alertmanager 镜像不支持直接展开配置里的环境变量，启动时把模板渲染到容器内 /tmp。
set -eu

template="${ALERT_TEMPLATE:-/etc/alertmanager/alertmanager.yml.tmpl}"
output="${ALERT_RENDERED_CONFIG:-/tmp/alertmanager.yml}"

for var in ALERT_SMTP_HOST ALERT_SMTP_PORT ALERT_SMTP_FROM ALERT_SMTP_REQUIRE_TLS ALERT_EMAIL_TO; do
  eval "value=\${$var:-}"
  if [ -z "$value" ]; then
    echo "alertmanager: 缺少环境变量 $var" >&2
    exit 1
  fi
done

umask 077
awk '
function repl(s, old, new,    i, out) {
  out = ""
  while ((i = index(s, old)) > 0) {
    out = out substr(s, 1, i - 1) new
    s = substr(s, i + length(old))
  }
  return out s
}
{
  line = $0
  line = repl(line, "${ALERT_SMTP_HOST}", ENVIRON["ALERT_SMTP_HOST"])
  line = repl(line, "${ALERT_SMTP_PORT}", ENVIRON["ALERT_SMTP_PORT"])
  line = repl(line, "${ALERT_SMTP_FROM}", ENVIRON["ALERT_SMTP_FROM"])
  line = repl(line, "${ALERT_SMTP_USER}", ENVIRON["ALERT_SMTP_USER"])
  line = repl(line, "${ALERT_SMTP_PASSWORD}", ENVIRON["ALERT_SMTP_PASSWORD"])
  line = repl(line, "${ALERT_EMAIL_TO}", ENVIRON["ALERT_EMAIL_TO"])
  line = repl(line, "${ALERT_SMTP_REQUIRE_TLS}", ENVIRON["ALERT_SMTP_REQUIRE_TLS"])
  print line
}
' "$template" >"$output"

if [ "${1:-}" = "--render-only" ]; then
  exit 0
fi

chmod 600 "$output"
exec alertmanager --config.file="$output" --storage.path=/alertmanager "$@"

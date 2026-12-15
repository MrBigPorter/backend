#!/usr/bin/env bash
# 包级测试门禁：每个 Go 包必须有测试；覆盖率不能是 0.0%；service 不低于 70%。
# 兼容 macOS 自带 bash 3.2：不使用 mapfile、关联数组、grep -P。
set -euo pipefail

PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MODE="full"

usage() {
	cat <<'EOF'
用法: check-package-tests.sh [--static]

  --static  不连数据库：只检查每个包目录下有 *_test.go（pre-commit 用）
  默认      连测试库跑 go test -cover ./...，检查无测试文件、0% 覆盖率、service ≥ 70%
           需要 TEST_DATABASE_URL，只允许指向独立测试库
EOF
}

case "${1:-}" in
--static) MODE="static" ;;
-h | --help)
	usage
	exit 0
	;;
"") ;;
*)
	echo "未知参数: $1" >&2
	usage >&2
	exit 2
	;;
esac

cd "$PROJECT_ROOT"

if [ "$MODE" = "static" ]; then
	problems=""
	count=0
	while IFS= read -r line; do
		[ -n "$line" ] || continue
		dir="${line%% *}"
		pkg="${line#* }"
		count=$((count + 1))
		# docs/swagger 是 swag 生成的文档包，由 router/swagger_test.go 间接覆盖。
		if [ "$pkg" = "blog/docs/swagger" ]; then
			continue
		fi
		set -- "$dir"/*_test.go
		if [ ! -e "$1" ]; then
			problems="${problems}  - ${pkg}：没有 *_test.go"$'\n'
		fi
	done <<EOF
$(go list -f '{{.Dir}} {{.ImportPath}}' ./...)
EOF

	if [ -n "$problems" ]; then
		echo "FAIL: 以下包没有测试文件："
		printf '%s' "$problems"
		exit 1
	fi
	echo "OK: ${count} 个包都有 *_test.go（静态检查，未运行测试）"
	exit 0
fi

if [ -z "${TEST_DATABASE_URL:-}" ]; then
	echo "TEST_DATABASE_URL 未设置，数据库用例会全部 skip；请指向独立测试库 blog_test" >&2
	exit 1
fi

log="$(mktemp "${TMPDIR:-/tmp}/h4-check-tests.XXXXXX")"
trap 'rm -f "$log"' EXIT

echo "运行 go test -count=1 -cover ./...（日志: ${log}）"
set +e
go test -count=1 -cover ./... >"$log" 2>&1
set -e

problems=""
warn=""
pkg_count=0
service_cov=""
pending_cov=""

while IFS= read -r line; do
	case "$line" in
	'?'*)
		pkg="$(printf '%s' "$line" | awk '{print $2}')"
		[ -n "$pkg" ] || continue
		pkg_count=$((pkg_count + 1))
		# blog/smoke 只有 smoke 构建标签，普通 go test 看不到它；
		# blog/docs/swagger 是 swag 生成的文档包，由 router/swagger_test.go 间接覆盖。
		if [ "$pkg" != "blog/smoke" ] && [ "$pkg" != "blog/docs/swagger" ]; then
			problems="${problems}  - ${pkg}：no test files"$'\n'
		fi
		pending_cov=""
		;;
	'ok '* | 'FAIL'*)
		pkg="$(printf '%s' "$line" | awk '{print $2}')"
		[ -n "$pkg" ] || continue
		pkg_count=$((pkg_count + 1))

		cov="$(printf '%s' "$line" | sed -nE 's/.*coverage: ([0-9.]+)%.*/\1/p')"
		[ -n "$cov" ] || cov="$pending_cov"
		pending_cov=""

		if [ -n "$cov" ]; then
			if awk -v c="$cov" 'BEGIN { exit !(c == 0) }'; then
				problems="${problems}  - ${pkg}：覆盖率 0.0%"$'\n'
			fi
			if [ "$pkg" = "blog/service" ]; then
				service_cov="$cov"
				if awk -v c="$cov" 'BEGIN { exit !(c < 70) }'; then
					problems="${problems}  - ${pkg}：覆盖率 ${cov}%，低于 70%"$'\n'
				fi
			fi
		fi

		case "$line" in
		FAIL*) warn="${warn}  - ${pkg}：有测试未通过"$'\n' ;;
		esac
		;;
	'coverage:'*)
		pending_cov="$(printf '%s' "$line" | sed -nE 's/coverage: ([0-9.]+)%.*/\1/p')"
		;;
	esac
done <"$log"

if ! grep -q 'coverage:' "$log"; then
	echo "FAIL: 没有解析到任何覆盖率输出，测试可能没有真正运行。日志：$log" >&2
	tail -20 "$log" >&2
	exit 1
fi

if [ -n "$warn" ]; then
	echo "注意：以下包有测试未通过；正确性由 make test 把关：" >&2
	printf '%s' "$warn" >&2
fi

if [ -n "$problems" ]; then
	echo "FAIL: 包级测试门禁未通过："
	printf '%s' "$problems"
	exit 1
fi

echo "OK: ${pkg_count} 个包已检查，无「没有测试文件 / 0% 覆盖率」（service ${service_cov:-未统计}%；blog/smoke 与 blog/docs/swagger 为约定豁免）"

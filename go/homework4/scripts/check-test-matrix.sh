#!/usr/bin/env bash
# 检查 OpenSpec 变更的 tasks.md 是否包含合法、完整的测试矩阵。
# 兼容 macOS 自带 bash 3.2：不使用 mapfile、关联数组、grep -P。
set -euo pipefail

PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MODE="staged"
CHANGES=()

usage() {
	cat <<'EOF'
用法: check-test-matrix.sh [--staged] [--all] [change-dir ...]

  --staged   只检查 git 暂存区涉及的变更（默认，pre-commit 用）
  --all      检查 openspec/changes 下所有活动变更，排除 archive
  change-dir 显式检查这些变更目录（也会自动定位其中的 tasks.md）

矩阵要求见 docs/adversarial-checklist.md §0.5。
EOF
}

for arg in "$@"; do
	case "$arg" in
	--staged) MODE="staged" ;;
	--all) MODE="all" ;;
	-h | --help)
		usage
		exit 0
		;;
	-*)
		echo "未知参数: $arg" >&2
		usage >&2
		exit 2
		;;
	*) CHANGES+=("$arg") ;;
	esac
done

if [ "${#CHANGES[@]}" -eq 0 ]; then
	case "$MODE" in
	all)
		while IFS= read -r file; do
			[ -n "$file" ] || continue
			CHANGES+=("$(dirname "$file")")
		done <<EOF
$(find "$PROJECT_ROOT/openspec/changes" -mindepth 2 -maxdepth 2 -name tasks.md -not -path '*/archive/*' | sort)
EOF
		;;
	staged)
		staged_list="$(git -C "$PROJECT_ROOT" diff --cached --name-only --diff-filter=ACMR --relative)"
		change_list="$(printf '%s\n' "$staged_list" | sed -nE 's#^openspec/changes/([^/]+)/.*#openspec/changes/\1#p' | grep -v '^openspec/changes/archive$' | sort -u || true)"
		while IFS= read -r rel; do
			[ -n "$rel" ] || continue
			CHANGES+=("$PROJECT_ROOT/$rel")
		done <<EOF
$change_list
EOF
		;;
	esac
fi

if [ "${#CHANGES[@]}" -eq 0 ]; then
	echo "没有需要检查的变更，跳过"
	exit 0
fi

trim() {
	printf '%s' "$1" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//'
}

is_placeholder() {
	case "$1" in
	"" | 无 | N/A | n/a | na | 待补 | TODO | TBD | 略 | - | —) return 0 ;;
	esac
	return 1
}

# 检查单个文件；返回 0 通过，1 失败。
check_file() {
	file="$1"
	rel="${file#"$PROJECT_ROOT"/}"

	if [ ! -f "$file" ]; then
		echo "跳过（没有 tasks.md）: $rel"
		return 0
	fi

	errs=""
	fail() {
		errs="${errs}  - $1
"
	}

	in_matrix=0
	header_ok=0
	line_no=0
	seen_zheng=0
	seen_fan=0
	seen_bing=0
	seen_guzhang=0
	seen_life=0
	seen_data=0
	seen_sec=0
	seen_keys="|"

	while IFS= read -r line || [ -n "$line" ]; do
		line_no=$((line_no + 1))

		if [ "$in_matrix" -eq 0 ]; then
			if printf '%s' "$line" | grep -qE '^#{2,3}[[:space:]]+.*测试矩阵'; then
				in_matrix=1
			fi
			continue
		fi

		# 矩阵节在下一个标题处结束。
		case "$line" in
		'#'*) break ;;
		esac

		case "$line" in
		'|'* | [[:space:]]'|'*) ;;
		*) continue ;;
		esac

		nf="$(printf '%s' "$line" | awk -F'|' '{print NF}')"
		if [ "$nf" -lt 4 ]; then
			fail "第 ${line_no} 行表格列数不足（需要 | 维度 | 状态 | 验证方式 |）"
			continue
		fi

		dim="$(trim "$(printf '%s' "$line" | awk -F'|' '{print $2}')")"
		status="$(trim "$(printf '%s' "$line" | awk -F'|' '{print $3}')")"
		verify="$(trim "$(printf '%s' "$line" | awk -F'|' '{print $4}')")"

		# 表头与分隔行。
		case "$dim" in
		维度)
			if [ "$status" = "状态" ]; then
				header_ok=1
			fi
			continue
			;;
		---* | :--*) continue ;;
		esac

		case "$dim" in
		正例) seen_zheng=1 ;;
		反例) seen_fan=1 ;;
		并发) seen_bing=1 ;;
		异常故障) seen_guzhang=1 ;;
		生命周期) seen_life=1 ;;
		数据量) seen_data=1 ;;
		安全) seen_sec=1 ;;
		*)
			fail "第 ${line_no} 行维度「${dim}」不合法"
			continue
			;;
		esac

		case "$seen_keys" in
		*"|${dim}|"*)
			fail "第 ${line_no} 行维度「${dim}」重复"
			continue
			;;
		esac
		seen_keys="${seen_keys}${dim}|"

		case "$status" in
		覆盖)
			if is_placeholder "$verify"; then
				fail "第 ${line_no} 行「${dim}」状态为覆盖，但验证列为空或占位符"
			fi
			;;
		不适用)
			if is_placeholder "$verify"; then
				fail "第 ${line_no} 行「${dim}」不适用，但原因为空或占位符"
			else
				bytes="$(printf '%s' "$verify" | LC_ALL=C wc -c | tr -d ' ')"
				if [ "$bytes" -lt 6 ]; then
					fail "第 ${line_no} 行「${dim}」不适用原因太短，请写具体原因"
				fi
			fi
			;;
		*)
			fail "第 ${line_no} 行「${dim}」状态为「${status}」，只能写「覆盖」或「不适用」"
			;;
		esac
	done <"$file"

	if [ "$in_matrix" -eq 0 ]; then
		fail "缺少「### 测试矩阵」小节"
	else
		if [ "$header_ok" -eq 0 ]; then
			fail "测试矩阵缺少表头（需要「维度」和「状态」两列）"
		fi

		missing=""
		[ "$seen_zheng" -eq 1 ] || missing="${missing}正例、"
		[ "$seen_fan" -eq 1 ] || missing="${missing}反例、"
		[ "$seen_bing" -eq 1 ] || missing="${missing}并发、"
		[ "$seen_guzhang" -eq 1 ] || missing="${missing}异常故障、"
		[ "$seen_life" -eq 1 ] || missing="${missing}生命周期、"
		[ "$seen_data" -eq 1 ] || missing="${missing}数据量、"
		[ "$seen_sec" -eq 1 ] || missing="${missing}安全、"
		if [ -n "$missing" ]; then
			missing="${missing%、}"
			fail "缺少维度：${missing}"
		fi
	fi

	if [ -n "$errs" ]; then
		echo "FAIL $rel"
		printf '%s' "$errs"
		echo "修复：在「### 测试矩阵」中补全七行；覆盖写测试名/命令/tasks 编号，不适用写具体原因。"
		return 1
	fi

	echo "OK: $rel 测试矩阵 7/7"
	return 0
}

failed=0
for change in "${CHANGES[@]}"; do
	if [ -d "$change" ]; then
		file="$change/tasks.md"
	else
		file="$change"
	fi
	if check_file "$file"; then
		:
	else
		failed=$((failed + 1))
	fi
done

if [ "$failed" -gt 0 ]; then
	echo "共 $failed 个变更未通过测试矩阵检查。"
	exit 1
fi

exit 0

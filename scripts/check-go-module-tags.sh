#!/usr/bin/env bash
# Go 子模块 tag 预检（发版门禁）。清单唯一事实源：scripts/release-go-modules.tsv。
#
# 规则：
#   - policy=tag 的 module：从其最新 <module>/v* tag 到目标 ref，目录内除 go.sum 外有任何改动，
#     就必须在发布窗口内打新的 <module>/vX.Y.Z 注记 tag，否则脚本非 0 退出。
#   - policy=internal 的 module（可执行入口/后台进程/示例/E2E）不发布子 tag。
#   - go.work 中出现的 module 必须在清单内登记，防止新增 module 被漏掉。
#   - go.mod 内对 policy=tag module 的 require 落后于其最新 tag、且依赖目录在该区间有
#     go.mod/go.sum 之外的变更时输出 WARN（不阻断）；发布批次内应升级内部 require 并在
#     GOWORK=off 下验证。
#
# 用法：bash scripts/check-go-module-tags.sh [--ref <ref>]
# 退出码：0 全部已对齐 / 1 有需要补打的子模块 tag / 2 清单或参数错误
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
MANIFEST="scripts/release-go-modules.tsv"
REF="HEAD"

usage() {
  cat <<'EOF'
用法: bash scripts/check-go-module-tags.sh [--ref <ref>]
  --ref <ref>  要审计的提交/分支/tag（默认 HEAD）
  -h, --help   显示此帮助
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --ref)
      [ $# -ge 2 ] || { echo "ERROR: --ref 需要参数" >&2; exit 2; }
      REF="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "ERROR: 未知参数 $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

REF_SHA="$(git rev-parse --verify --quiet "${REF}^{commit}")" || {
  echo "ERROR: ref 不存在：$REF" >&2
  exit 2
}
[ -f "$MANIFEST" ] || { echo "ERROR: 缺少清单 $MANIFEST" >&2; exit 2; }

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT
PENDING="$TMP_DIR/pending"
: > "$PENDING"

manifest_field() {
  awk -F '\t' -v d="$1" -v col="$2" '
    !/^[[:space:]]*#/ && $1 == d { print $col; exit }
  ' "$MANIFEST"
}

TAG_MODULES=""
INTERNAL_MODULES=""
while IFS=$'\t' read -r dir policy reason || [ -n "${dir:-}" ]; do
  case "$dir" in
    ''|\#*) continue ;;
  esac
  case "$policy" in
    tag|internal) ;;
    *)
      echo "ERROR: $MANIFEST 中 $dir 的 policy 非法：$policy（只允许 tag|internal）" >&2
      exit 2
      ;;
  esac
  [ -d "$dir" ] || { echo "ERROR: 清单中的 module 目录不存在：$dir" >&2; exit 2; }
  if [ "$policy" = "tag" ]; then
    TAG_MODULES="${TAG_MODULES}${TAG_MODULES:+ }$dir"
  else
    INTERNAL_MODULES="${INTERNAL_MODULES}${INTERNAL_MODULES:+ }$dir"
  fi
done < "$MANIFEST"

# go.work 中的 module 必须全部登记在清单里（防止新增 module 漏分类）。
WORK_MODULES="$(git show "${REF}:go.work" | awk '
  /^[[:space:]]*use[[:space:]]*\(/ { inuse=1; next }
  inuse && /^[[:space:]]*\)/ { inuse=0; next }
  inuse {
    line=$0
    sub(/[[:space:]]*\/\/.*$/, "", line)
    sub(/^[[:space:]]+/, "", line)
    sub(/[[:space:]]+$/, "", line)
    if (line != "") { sub(/^\.\//, "", line); print line }
    next
  }
  /^[[:space:]]*use[[:space:]]+\.\// {
    line=$0
    sub(/[[:space:]]*\/\/.*$/, "", line)
    n=split(line, a, /[[:space:]]+/)
    p=a[n]; sub(/^\.\//, "", p); print p
  }
')"

for wm in $WORK_MODULES; do
  if [ -z "$(manifest_field "$wm" 2)" ]; then
    echo "ERROR: go.work 中的 module 未登记到清单：$wm（请在 $MANIFEST 中登记 policy=tag|internal）" >&2
    exit 2
  fi
done
for tm in $TAG_MODULES; do
  if ! printf '%s\n' "$WORK_MODULES" | grep -qx "$tm"; then
    echo "ERROR: policy=tag 的 module 不在 go.work 中：$tm" >&2
    exit 2
  fi
done

echo "Go 子模块 tag 审计：ref=$REF ($REF_SHA)"

for dir in $TAG_MODULES; do
  latest="$(git tag --merged "$REF" --list "$dir/v*" --sort=-v:refname | head -n 1 || true)"
  if [ -z "$latest" ]; then
    echo "PENDING $dir  (尚无 $dir/v* tag)"
    echo "$dir" >> "$PENDING"
    continue
  fi

  # go.sum 只是校验和文件，单独变化不要求重打模块 tag。
  changed="$(git diff --name-only "$latest" "$REF" -- "$dir" | grep -v '/go\.sum$' || true)"
  if [ -n "$changed" ]; then
    n="$(printf '%s\n' "$changed" | grep -c . || true)"
    echo "PENDING $dir  last=$latest  changed_files=$n (不含 go.sum)"
    git log --oneline "$latest..$REF" -- "$dir" | head -n 8 | sed 's/^/    /'
    echo "$dir" >> "$PENDING"
  else
    echo "OK      $dir  last=$latest"
  fi

  # 直接/间接 require 落后于依赖 module 最新 tag → 提醒，在发布批次中一并升级。
  while IFS=$'\t' read -r dep req; do
    [ -n "$dep" ] || continue
    [ "$(manifest_field "$dep" 2)" = "tag" ] || continue
    dep_latest="$(git tag --merged "$REF" --list "$dep/v*" --sort=-v:refname | head -n 1 || true)"
    [ -n "$dep_latest" ] || continue
    dep_latest_ver="${dep_latest#"$dep/"}"
    if [ "$req" != "$dep_latest_ver" ]; then
      dep_req_tag="${dep}/${req}"
      if ! git rev-parse --verify --quiet "${dep_req_tag}^{commit}" >/dev/null 2>&1; then
        echo "WARN    ${dir}/go.mod requires ${dep} ${req}（该 tag 不存在），最新 tag 为 ${dep_latest_ver}"
      else
        # 仅 go.mod / go.sum 差异（checksum、tidy 补丁）不视为需要升级 require 的代码变更。
        dep_changed="$(git diff --name-only "${dep_req_tag}" "${dep_latest}" -- "${dep}" | grep -v -E '(^|/)(go\.mod|go\.sum)$' || true)"
        if [ -n "$dep_changed" ]; then
          echo "WARN    ${dir}/go.mod requires ${dep} ${req}，最新 tag 为 ${dep_latest_ver}（依赖有代码变更）"
        fi
      fi
    fi
  done <<EOF
$(git show "${REF}:$dir/go.mod" 2>/dev/null | awk '
  /^[[:space:]]*github\.com\/morehao\/ark-iam\// {
    path=$1; ver=$2
    sub(/^github\.com\/morehao\/ark-iam\//, "", path)
    print path "\t" ver
  }
' || true)
EOF
done

for dir in $INTERNAL_MODULES; do
  echo "SKIP    $dir  (internal，不发布子 tag)"
done

if [ -s "$PENDING" ]; then
  echo
  echo "RESULT: 需要补打子模块 tag：$(tr '\n' ' ' < "$PENDING")"
  echo "下一步：按 AGENTS.md「Go 子模块 tag 发版规则」发同批 <dir>/vX.Y.Z 注记 tag（并先对齐 go.mod 内部依赖）。"
  exit 1
fi

echo
echo "RESULT: 所有 policy=tag 的 Go 子模块均已对齐 $REF"
exit 0

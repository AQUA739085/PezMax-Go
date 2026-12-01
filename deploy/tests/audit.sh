#!/usr/bin/env bash
# G-0 backend truth audit: one command against the local compose stack.
#
# It reads every credential from the repository .env files, never from this
# script. Expected findings (stale docs / missing endpoints / fake-green
# claims) are printed as `FIND` lines and do not fail the run; a failing
# `ERROR` line means the environment itself is not usable.
#
# Usage:
#   cp .env.example .env && cp k_admin/.env.example k_admin/.env   # once
#   docker compose --profile app up -d postgres redis minio minio-init
#   (cd k_admin && go run .) &                                     # backend on 9033
#   bash deploy/tests/audit.sh [--stop-redis]
#
# Options:
#   --keep          keep disposable users/files/reports in PostgreSQL
#   --stop-redis    run the Redis outage probe (briefly stops the local Redis
#                   container; off by default so shared environments are safe)
#   --skip-manifest skip the public MinIO image manifest probe
set -uo pipefail

ROOT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
ENV_INFRA="$ROOT_DIR/.env"
ENV_APP="$ROOT_DIR/k_admin/.env"
KEEP_DATA=0
STOP_REDIS=0
SKIP_MANIFEST=0
for arg in "$@"; do
  case "$arg" in
    --keep) KEEP_DATA=1 ;;
    --stop-redis) STOP_REDIS=1 ;;
    --skip-manifest) SKIP_MANIFEST=1 ;;
    *) echo "unknown option: $arg" >&2; exit 2 ;;
  esac
done

if [ ! -f "$ENV_INFRA" ] || [ ! -f "$ENV_APP" ]; then
  echo "missing .env files: copy .env.example and k_admin/.env.example first" >&2
  exit 2
fi
# .env files must be shell-safe: quote values containing $, spaces or #.
# They are sourced below, so unquoted special characters are re-expanded.
set -a
# shellcheck disable=SC1090
. "$ENV_INFRA"
# shellcheck disable=SC1090
. "$ENV_APP"
set +a

BASE_URL="${KADMIN_AUDIT_BASE_URL:-http://127.0.0.1:${KADMIN_APP_PORT:-9033}}"
PG_CONTAINER="${KADMIN_AUDIT_PG_CONTAINER:-pezmax-go-postgres}"
REDIS_CONTAINER="${KADMIN_AUDIT_REDIS_CONTAINER:-pezmax-go-redis}"
MINIO_CONTAINER="${KADMIN_AUDIT_MINIO_CONTAINER:-pezmax-go-minio}"
HTTP_PREFIX="${KADMIN_AUTH_REDIS_PREFIX:-kadmin:vbenapi:auth}"
REDIS_DB="${KADMIN_REDIS_DB:-0}"
JWT_ISSUER="${KADMIN_JWT_ISSUER:-kadmin-vbenapi}"

if [ -z "${KADMIN_JWT_SECRET:-}" ]; then
  echo "KADMIN_JWT_SECRET is empty; refusing to mint test tokens" >&2
  exit 2
fi
for bin in curl node docker; do
  command -v "$bin" >/dev/null 2>&1 || { echo "missing dependency: $bin" >&2; exit 2; }
done
for name in "$PG_CONTAINER" "$REDIS_CONTAINER" "$MINIO_CONTAINER"; do
  docker inspect -f '{{.State.Running}}' "$name" 2>/dev/null | grep -q true || {
    echo "container $name is not running; start the compose stack first" >&2
    exit 2
  }
done

TMP_DIR=$(mktemp -d)
BODY="$TMP_DIR/body.json"
HEADERS="$TMP_DIR/headers.txt"
USER_IDS=()
SESSION_TOKENS=()
REDIS_STOPPED=0
COUNT_VERIFIED=0
COUNT_STALE=0
COUNT_MISSING=0
COUNT_FAKE=0
COUNT_EXPECTED_MISSING=0
COUNT_ERROR=0
AUDIT_STARTED=$(date '+%Y-%m-%d %H:%M:%S')

cleanup() {
  local rc=$?
  trap - EXIT
  if [ "$REDIS_STOPPED" = 1 ]; then
    docker start "$REDIS_CONTAINER" >/dev/null 2>&1 || true
  fi
  if [ "$KEEP_DATA" != 1 ] && [ ${#USER_IDS[@]} -gt 0 ]; then
    local ids
    ids=$(IFS=,; echo "${USER_IDS[*]}")
    psql_q "DELETE FROM ptmj_notification WHERE upload_user_id IN ($ids) OR material_id IN (SELECT file_id FROM ptmj_file WHERE user_id IN ($ids));" >/dev/null 2>&1 || true
    psql_q "DELETE FROM ptmj_file_download WHERE user_id IN ($ids);" >/dev/null 2>&1 || true
    psql_q "DELETE FROM ptmj_report WHERE user_id IN ($ids) OR file_id IN (SELECT file_id FROM ptmj_file WHERE user_id IN ($ids));" >/dev/null 2>&1 || true
    psql_q "DELETE FROM ptmj_file WHERE user_id IN ($ids);" >/dev/null 2>&1 || true
    psql_q "DELETE FROM ptmj_security WHERE user_id IN ($ids);" >/dev/null 2>&1 || true
    psql_q "DELETE FROM ptmj_user WHERE user_id IN ($ids);" >/dev/null 2>&1 || true
  fi
  rm -rf "$TMP_DIR"
  exit "$rc"
}
trap cleanup EXIT INT TERM

psql_q() {
  docker exec -e PGPASSWORD="${KADMIN_DB_PASSWORD:-}" "$PG_CONTAINER" \
    psql -U "${KADMIN_DB_USER:-postgres}" -d "${KADMIN_DB_NAME:-postgres}" -tA -c "$1"
}
redis_cli() {
  docker exec -e REDISCLI_AUTH="${KADMIN_REDIS_PASSWORD:-}" "$REDIS_CONTAINER" \
    redis-cli -n "$REDIS_DB" "$@"
}
sha256_hex() {
  printf '%s' "$1" | sha256sum | cut -d' ' -f1
}
rand_hex() {
  node -e 'process.stdout.write(require("crypto").randomBytes(6).toString("hex"))'
}
rand_password() {
  node -e 'process.stdout.write("G0" + require("crypto").randomBytes(12).toString("hex") + "!")'
}
rand_code() {
  node -e 'process.stdout.write(String(require("crypto").randomInt(0, 1000000)).padStart(6, "0"))'
}
json_quote() {
  node -e 'process.stdout.write(JSON.stringify(process.argv[1]))' "$1"
}
jget() {
  node -e '
    const fs = require("fs");
    let value = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
    for (const key of process.argv[2].split(".")) value = value == null ? undefined : value[key];
    process.stdout.write(value == null ? "" : String(value));
  ' "$BODY" "$1"
}
sign_admin_jwt() {
  node -e '
    const crypto = require("crypto");
    const [secret, issuer, userId, jti] = process.argv.slice(1);
    const b64 = (value) => Buffer.from(JSON.stringify(value)).toString("base64url");
    const now = Math.floor(Date.now() / 1000);
    const head = b64({ alg: "HS256", typ: "JWT" });
    const body = b64({ exp: now + 3600, iat: now, iss: issuer, jti, typ: "access", userId: Number(userId) });
    const sig = crypto.createHmac("sha256", secret).update(head + "." + body).digest("base64url");
    process.stdout.write(head + "." + body + "." + sig);
  ' "$KADMIN_JWT_SECRET" "$JWT_ISSUER" "$1" "$2"
}
mint_captcha() {
  CAP_ID="g0$(rand_hex)"
  CAP_CODE=$(rand_code)
  local digest key
  digest=$(node -e '
    const crypto = require("crypto");
    process.stdout.write(crypto.createHmac("sha256", process.argv[1])
      .update(process.argv[2] + ":" + process.argv[3].toUpperCase()).digest("base64url"));
  ' "$KADMIN_JWT_SECRET" "$CAP_ID" "$CAP_CODE")
  key="$HTTP_PREFIX:security:captcha:$(sha256_hex "$CAP_ID")"
  [ "$(redis_cli SET "$key" "$digest" EX 300)" = "OK" ]
}
call() { # METHOD PATH TOKEN JSON_BODY
  local method=$1 path=$2 token=$3 payload=${4:-}
  local args=(-sS -X "$method" -D "$HEADERS" -o "$BODY" -w '%{http_code}' -H 'Accept: application/json')
  [ -n "$token" ] && args+=(-H "Authorization: Bearer $token")
  if [ -n "$payload" ]; then
    args+=(-H 'Content-Type: application/json' --data-binary "$payload")
  fi
  curl "${args[@]}" "$BASE_URL$path"
}
pass() {
  COUNT_VERIFIED=$((COUNT_VERIFIED + 1))
  printf 'PASS  %-12s %s\n' "$1" "$2"
}
finding() { # ID CATEGORY DESC DETAIL
  case "$2" in
    文档过期) COUNT_STALE=$((COUNT_STALE + 1)) ;;
    未实现) COUNT_MISSING=$((COUNT_MISSING + 1)) ;;
    假绿) COUNT_FAKE=$((COUNT_FAKE + 1)) ;;
  esac
  printf 'FIND  %-12s [%s] %s | %s\n' "$1" "$2" "$3" "$4"
}
expected_missing() {
  COUNT_EXPECTED_MISSING=$((COUNT_EXPECTED_MISSING + 1))
  printf 'FIND  %-12s [未实现] %s | HTTP %s\n' "$1" "$2" "$3"
}
unexpected() {
  COUNT_ERROR=$((COUNT_ERROR + 1))
  printf 'ERROR %-12s %s | expected=%s actual=%s\n' "$1" "$2" "$3" "$4"
}
expect_code() { # ID EXPECTED METHOD PATH TOKEN BODY DESC
  local actual
  actual=$(call "$3" "$4" "$5" "${6:-}")
  if [ "$actual" = "$2" ]; then pass "$1" "$7 (HTTP $actual)"; else unexpected "$1" "$7" "$2" "$actual"; fi
}
body_has() {
  grep -q -- "$1" "$BODY"
}

echo "== G-0 backend audit =="
echo "base=$BASE_URL db=$KADMIN_DB_NAME redis_db=$REDIS_DB started=$AUDIT_STARTED"
echo

echo "-- environment --"
code=$(call GET /datum/user/captchaImage "" "")
if [ "$code" = 200 ]; then pass ENV-01 "后端存活，桌面端验证码接口 200"; else echo "backend not reachable: HTTP $code" >&2; exit 2; fi

echo
echo "-- auth/session --"
ALICE=$(rand_hex)
BOB=$(rand_hex)
CAROL=$(rand_hex)
DAVE=$(rand_hex)
ALICE_PASS=$(rand_password)
BOB_PASS=$(rand_password)
CAROL_PASS=$(rand_password)
DAVE_PASS=$(rand_password)
ALICE_NAME="g0a_$ALICE"
BOB_NAME="g0b_$BOB"
CAROL_NAME="g0c_$CAROL"
DAVE_NAME="g0d_$DAVE"
register_user() { # NAME PASSWORD
  local name=$1 password=$2
  mint_captcha || { echo "captcha mint failed" >&2; exit 2; }
  local payload
  payload=$(printf '{"username":"%s","password":"%s","confirmPassword":"%s","securityQuestionOne":"question one","securityAnswerOne":"answer-one","securityQuestionTwo":"question two","securityAnswerTwo":"answer-two","securityQuestionThree":"question three","securityAnswerThree":"answer-three","code":"%s","uuid":"%s","avatar":""}' \
    "$name" "$password" "$password" "$CAP_CODE" "$CAP_ID")
  local code
  code=$(call POST /datum/user/register "" "$payload")
  [ "$code" = 200 ] || { unexpected AUTH-REG "注册 $name" 200 "$code"; return 1; }
  REGISTERED_ID=$(psql_q "SELECT user_id FROM ptmj_user WHERE user_name = '$name'")
  [ -n "$REGISTERED_ID" ] || { unexpected AUTH-REG "注册 $name 后未查到 user_id" "non-empty" "empty"; return 1; }
  USER_IDS+=("$REGISTERED_ID")
  return 0
}
login_user() { # NAME PASSWORD
  mint_captcha || return 1
  local payload
  payload=$(printf '{"username":"%s","password":"%s","uuid":"%s","code":"%s"}' "$1" "$2" "$CAP_ID" "$CAP_CODE")
  local code token
  code=$(call POST /datum/user/login "" "$payload")
  [ "$code" = 200 ] || { unexpected AUTH-LOGIN "登录 $1" 200 "$code"; return 1; }
  token=$(jget data.token)
  [ -n "$token" ] || { unexpected AUTH-LOGIN "登录 $1 未返回 token" "non-empty" "empty"; return 1; }
  LOGIN_TOKEN=$token
  SESSION_TOKENS+=("$LOGIN_TOKEN")
  return 0
}

register_user "$ALICE_NAME" "$ALICE_PASS" || exit 2
ALICE_ID=$REGISTERED_ID
pass AUTH-01 "注册+登录前置：$ALICE_NAME 注册成功（user_id=$ALICE_ID）"
register_user "$BOB_NAME" "$BOB_PASS" || exit 2
BOB_ID=$REGISTERED_ID
pass AUTH-02 "举报账号注册成功（user_id=$BOB_ID）"
register_user "$CAROL_NAME" "$CAROL_PASS" || exit 2
CAROL_ID=$REGISTERED_ID
pass AUTH-03 "封号测试账号注册成功（user_id=$CAROL_ID）"
register_user "$DAVE_NAME" "$DAVE_PASS" || exit 2
DAVE_ID=$REGISTERED_ID
pass AUTH-04 "密保重置测试账号注册成功（user_id=$DAVE_ID）"

login_user "$ALICE_NAME" "$ALICE_PASS" || exit 2
ALICE_TOKEN=$LOGIN_TOKEN
login_user "$BOB_NAME" "$BOB_PASS" || exit 2
BOB_TOKEN=$LOGIN_TOKEN
login_user "$CAROL_NAME" "$CAROL_PASS" || exit 2
CAROL_TOKEN=$LOGIN_TOKEN
login_user "$DAVE_NAME" "$DAVE_PASS" || exit 2
DAVE_TOKEN=$LOGIN_TOKEN
pass AUTH-05 "datum 登录返回不透明会话 token"

session_key="$HTTP_PREFIX:datum:datum:session:$(sha256_hex "$ALICE_TOKEN")"
ttl=$(redis_cli TTL "$session_key")
if [ "$ttl" -gt 3600 ] && [ "$ttl" -le 432000 ]; then
  pass AUTH-06 "会话 TTL=${ttl}s（约 120h，符合 datumSessionTTLDefault）"
else
  finding AUTH-06 文档过期 "会话 TTL 与 120h 契约不符" "redis TTL=$ttl"
fi

code=$(call GET /datum/user/getInfo "$ALICE_TOKEN" "")
if [ "$code" = 200 ]; then pass AUTH-07 "带会话 getInfo 200"; else unexpected AUTH-07 "带会话 getInfo" 200 "$code"; fi
code=$(call GET /datum/user/getInfo "" "")
if [ "$code" = 401 ]; then pass AUTH-08 "无 token getInfo 401"; else unexpected AUTH-08 "无 token getInfo" 401 "$code"; fi

# password reset via security questions: step 1 consumes captcha and mints a ticket
mint_captcha || exit 2
code=$(call GET "/datum/user/securityQuestions?userName=$(node -e 'process.stdout.write(encodeURIComponent(process.argv[1]))' "$DAVE_NAME")&uuid=$CAP_ID&code=$CAP_CODE" "" "")
if [ "$code" = 200 ]; then
  DAVE_NEW_PASS=$(rand_password)
  reset_payload=$(printf '{"username":"%s","uuid":"%s","code":"%s","securityAnswerOne":"answer-one","securityAnswerTwo":"answer-two","securityAnswerThree":"answer-three","newPassword":"%s","confirmPassword":"%s"}' \
    "$DAVE_NAME" "$CAP_ID" "$CAP_CODE" "$DAVE_NEW_PASS" "$DAVE_NEW_PASS")
  code=$(call POST /datum/user/resetPasswordBySecurity "" "$reset_payload")
  if [ "$code" = 200 ]; then
    pass AUTH-09 "密保校验通过后可重置密码"
    old_code=$(call GET /datum/user/getInfo "$DAVE_TOKEN" "")
    if [ "$old_code" = 401 ]; then pass AUTH-10 "改密后旧会话立即 401（密码哈希校验失效）"; else unexpected AUTH-10 "改密后旧会话" 401 "$old_code"; fi
    login_user "$DAVE_NAME" "$DAVE_NEW_PASS" || exit 2
    DAVE_TOKEN=$LOGIN_TOKEN
    pass AUTH-11 "新密码可重新登录"
  else
    unexpected AUTH-09 "密保重置密码" 200 "$code"
  fi
else
  unexpected AUTH-09 "获取密保问题" 200 "$code"
fi

# ban via the admin API: session invalidation and login rejection must be immediate
ADMIN_ID=$(psql_q "SELECT id FROM goadmin_users WHERE status = 'enable' ORDER BY id LIMIT 1")
OPERATOR_ID=$(psql_q "SELECT id FROM goadmin_users WHERE status = 'enable' AND username <> 'admin' ORDER BY id LIMIT 1")
ADMIN_TOKEN=$(sign_admin_jwt "$ADMIN_ID" "g0-admin-$(rand_hex)")
if [ -n "$OPERATOR_ID" ]; then OPERATOR_TOKEN=$(sign_admin_jwt "$OPERATOR_ID" "g0-operator-$(rand_hex)"); fi
pass AUTH-12 "管理端 JWT 自签成功（admin id=$ADMIN_ID，未使用登录密码）"

ban_payload() { # STATUS
  local hash status=$1
  hash=$(psql_q "SELECT password FROM ptmj_user WHERE user_id = $CAROL_ID")
  node -e '
    process.stdout.write(JSON.stringify({
      userName: process.argv[1], password: process.argv[2], avatar: "", count: 0,
      status: process.argv[3], creatBy: "", createTime: "", updateBy: "", updateTime: "",
      remark: "g0 audit"
    }));
  ' "$CAROL_NAME" "$hash" "$status"
}
code=$(call PUT "/api/platform-users/$CAROL_ID" "$ADMIN_TOKEN" "$(ban_payload 0)")
if [ "$code" = 200 ]; then pass AUTH-13 "管理端封号接口 PUT /api/platform-users/{id} 200"; else unexpected AUTH-13 "管理端封号" 200 "$code"; fi
code=$(call GET /datum/user/getInfo "$CAROL_TOKEN" "")
if [ "$code" = 401 ] && body_has "账号已被停用"; then
  pass AUTH-14 "封号后存量会话立即 401（账号已被停用）"
else
  finding AUTH-14 假绿 "封号后存量会话未按要求失效" "HTTP $code body=$(head -c 120 "$BODY")"
fi
mint_captcha || exit 2
code=$(call POST /datum/user/login "" "$(printf '{"username":"%s","password":"%s","uuid":"%s","code":"%s"}' "$CAROL_NAME" "$CAROL_PASS" "$CAP_ID" "$CAP_CODE")")
if [ "$code" = 403 ]; then pass AUTH-15 "封号后重新登录 403"; else unexpected AUTH-15 "封号后重新登录" 403 "$code"; fi

echo
echo "-- download range/etag/record --"
cat > "$TMP_DIR/sample.pdf" <<'PDF'
%PDF-1.4
1 0 obj<</Type/Catalog>>endobj
trailer<</Root 1 0 R>>
%%EOF
PDF
FILE_SIZE=$(wc -c < "$TMP_DIR/sample.pdf" | tr -d '[:space:]')
UPLOAD_FILE_PATH="$TMP_DIR/sample.pdf"
if command -v cygpath >/dev/null 2>&1; then
  UPLOAD_FILE_PATH=$(cygpath -w "$TMP_DIR/sample.pdf")
fi
upload_file() { # TOKEN NAME
  local token=$1 name=$2
  local code
  code=$(curl -sS -X POST -D "$HEADERS" -o "$BODY" -w '%{http_code}' \
    -H "Authorization: Bearer $token" -H 'Accept: application/json' \
    -F "file=@$UPLOAD_FILE_PATH;filename=$name" \
    -F "fileSubject=$name" -F "fileSchool=Regression" -F "fileYear=2026" -F "fileType=4" \
    "$BASE_URL/datum/file")
  if [ "$code" != 200 ]; then unexpected UPLOAD "上传 $name" 200 "$code"; return 1; fi
  UPLOADED_FILE_ID=$(jget data.fileId)
  [ -n "$UPLOADED_FILE_ID" ] || { unexpected UPLOAD "上传 $name 未返回 fileId" "non-empty" "empty"; return 1; }
  return 0
}
F1_NAME="g0-file-$ALICE-1.pdf"
upload_file "$ALICE_TOKEN" "$F1_NAME" || exit 2
F1=$UPLOADED_FILE_ID
pass UPLOAD-01 "multipart 上传 PDF 成功（file_id=$F1）"

code=$(curl -sS -X GET -D "$HEADERS" -o "$TMP_DIR/range.bin" -w '%{http_code}' \
  -H "Authorization: Bearer $ALICE_TOKEN" -H 'Range: bytes=0-9' \
  "$BASE_URL/datum/download/file?fileId=$F1")
etag=$(grep -i '^etag:' "$HEADERS" | tr -d '\r' | cut -d' ' -f2-)
content_range=$(grep -i '^content-range:' "$HEADERS" | tr -d '\r' | cut -d' ' -f2-)
if [ "$code" = 206 ] && [ "$content_range" = "bytes 0-9/$FILE_SIZE" ]; then
  pass DOWNLOAD-01 "Range 0-9 返回 206，Content-Range=$content_range"
else
  unexpected DOWNLOAD-01 "Range 下载" "206 bytes 0-9/$FILE_SIZE" "$code $content_range"
fi
if printf '%s' "$etag" | grep -Eq '^"datum-[0-9]+-[0-9]+"$'; then
  pass DOWNLOAD-02 "强 ETag=$etag（If-Range 续传可用）"
else
  unexpected DOWNLOAD-02 "ETag 形状" '"datum-<id>-<size>"' "$etag"
fi
records=$(psql_q "SELECT count(*) FROM ptmj_file_download WHERE user_id = $ALICE_ID AND file_id = $F1")
if [ "$records" -ge 1 ]; then pass DOWNLOAD-03 "下载记录落库 ptmj_file_download count=$records"; else finding DOWNLOAD-03 未实现 "下载未落库" "count=$records"; fi

echo
echo "-- exam file audit chain --"
code=$(call GET "/api/exam-file-audit/pending?page=1&pageSize=50&fileName=$(node -e 'process.stdout.write(encodeURIComponent(process.argv[1]))' "$F1_NAME")" "$ADMIN_TOKEN" "")
pending_total=$(jget data.total)
if [ "$code" = 200 ] && [ "$pending_total" -ge 1 ]; then pass AUDIT-01 "待审队列可见新上传（total=$pending_total）"; else unexpected AUDIT-01 "待审队列" "200 total>=1" "$code total=$pending_total"; fi

approve_payload=$(printf '{"fileIds":[%s],"kind":"exam"}' "$F1")
code=$(call POST /api/exam-file-audit/approve "$ADMIN_TOKEN" "$approve_payload")
approved=$(jget data.approved)
status=$(psql_q "SELECT file_status FROM ptmj_file WHERE file_id = $F1")
if [ "$code" = 200 ] && [ "$approved" = 1 ] && [ "$status" = 1 ]; then pass AUDIT-02 "批量通过 0→1（approved=$approved）"; else unexpected AUDIT-02 "批量通过" "200 approved=1 status=1" "$code approved=$approved status=$status"; fi

F2_NAME="g0-file-$ALICE-2.pdf"
upload_file "$ALICE_TOKEN" "$F2_NAME" || exit 2
F2=$UPLOADED_FILE_ID
reject_payload=$(node -e 'process.stdout.write(JSON.stringify({fileId:Number(process.argv[1]),reason:"g0 audit clarity",kind:"exam"}))' "$F2")
code=$(call POST /api/exam-file-audit/reject "$ADMIN_TOKEN" "$reject_payload")
status=$(psql_q "SELECT file_status FROM ptmj_file WHERE file_id = $F2")
notices=$(psql_q "SELECT count(*) FROM ptmj_notification WHERE notify_type = '4' AND material_id = $F2")
if [ "$code" = 200 ] && [ "$status" = 2 ] && [ "$notices" -ge 1 ]; then pass AUDIT-03 "驳回 0→2 且生成 type-4 通知"; else unexpected AUDIT-03 "驳回链路" "200 status=2 notice>=1" "$code status=$status notice=$notices"; fi

F3_NAME="g0-file-$ALICE-3.pdf"
F4_NAME="g0-file-$ALICE-4.pdf"
upload_file "$ALICE_TOKEN" "$F3_NAME" || exit 2
F3=$UPLOADED_FILE_ID
upload_file "$ALICE_TOKEN" "$F4_NAME" || exit 2
F4=$UPLOADED_FILE_ID
code=$(call POST /api/exam-file-audit/approve-user "$ADMIN_TOKEN" "$(printf '{"userId":%s,"kind":"exam"}' "$ALICE_ID")")
approved=$(jget data.approved)
statuses=$(psql_q "SELECT count(*) FROM ptmj_file WHERE file_id IN ($F3,$F4) AND file_status = 1")
if [ "$code" = 200 ] && [ "$approved" -ge 2 ] && [ "$statuses" = 2 ]; then pass AUDIT-04 "按用户一键通过（approved=$approved）"; else unexpected AUDIT-04 "按用户通过" "200 approved>=2 statuses=2" "$code approved=$approved statuses=$statuses"; fi

# report flow: the reported queue requires status=3 AND a still-pending report,
# while /datum/report/audit result=1 sets status=3 and resolves that report.
report_payload=$(printf '{"fileId":%s,"reason":"g0 audit report"}' "$F1")
code=$(call POST /datum/report "$BOB_TOKEN" "$report_payload")
report_id=$(jget data.reportId)
status_after_report=$(psql_q "SELECT file_status FROM ptmj_file WHERE file_id = $F1")
if [ "$code" = 200 ] && [ -n "$report_id" ] && [ "$status_after_report" = 1 ]; then
  pass REPORT-01 "举报提交成功（report_id=$report_id）且 file_status 仍为 1"
else
  unexpected REPORT-01 "提交举报" "200 reportId status=1" "$code report=$report_id status=$status_after_report"
fi
code=$(call GET "/api/exam-file-audit/reported?page=1&pageSize=50" "$ADMIN_TOKEN" "")
queue_total=$(jget data.total)
if [ "$code" = 200 ] && [ "$queue_total" = 0 ]; then
  finding REPORT-02 假绿 "举报后 reported 队列仍为空（队列要求 file_status=3）" "HTTP 200 total=$queue_total"
else
  unexpected REPORT-02 "举报后 reported 队列" "200 total=0" "$code total=$queue_total"
fi
code=$(call POST "/datum/report/audit/$report_id" "$ADMIN_TOKEN" '{"result":"1","remark":"g0 audit upheld"}')
status_after_verdict=$(psql_q "SELECT file_status FROM ptmj_file WHERE file_id = $F1")
result_after_verdict=$(psql_q "SELECT result FROM ptmj_report WHERE report_id = $report_id")
if [ "$code" = 200 ] && [ "$status_after_verdict" = 3 ] && [ "$result_after_verdict" = 1 ]; then
  pass REPORT-03 "举报审核属实：file_status=3 且举报单 result=1（已结案）"
else
  unexpected REPORT-03 "举报审核属实" "200 status=3 result=1" "$code status=$status_after_verdict result=$result_after_verdict"
fi
code=$(call GET "/api/exam-file-audit/reported?page=1&pageSize=50" "$ADMIN_TOKEN" "")
queue_total=$(jget data.total)
if [ "$code" = 200 ] && [ "$queue_total" = 0 ]; then
  finding REPORT-04 假绿 "举报审核后 reported 队列仍为 0（无待处理举报）" "HTTP 200 total=$queue_total"
else
  unexpected REPORT-04 "结案后 reported 队列" "200 total=0" "$code total=$queue_total"
fi
code=$(call POST /api/exam-file-audit/audit "$ADMIN_TOKEN" "$(printf '{"fileId":%s,"decision":"approve","reason":"g0 audit review"}' "$F1")")
message=$(jget message)
if [ "$code" = 400 ] && printf '%s' "$message" | grep -q "没有待处理的举报"; then
  finding REPORT-05 假绿 "正常流程下被举报复审端点不可达（400 该文件没有待处理的举报）" "HTTP 400 message=$message"
else
  unexpected REPORT-05 "复审端点可达性" "400 没有待处理的举报" "$code $message"
fi
# force the precondition to prove the endpoint itself works, then restore
psql_q "UPDATE ptmj_report SET result = '0' WHERE report_id = $report_id" >/dev/null
call GET "/api/exam-file-audit/reported?page=1&pageSize=50" "$ADMIN_TOKEN" "" >/dev/null
queue_total=$(jget data.total)
if [ "$queue_total" -ge 1 ]; then
  pass REPORT-06 "人工置回待处理举报后 reported 队列可见（total=$queue_total，证明仅状态机不可达）"
else
  unexpected REPORT-06 "强制待处理后的 reported 队列" "total>=1" "total=$queue_total"
fi
code=$(call POST /api/exam-file-audit/audit "$ADMIN_TOKEN" "$(printf '{"fileId":%s,"decision":"approve","reason":"g0 audit forced review"}' "$F1")")
status_after_review=$(psql_q "SELECT file_status FROM ptmj_file WHERE file_id = $F1")
result_after_review=$(psql_q "SELECT result FROM ptmj_report WHERE report_id = $report_id")
if [ "$code" = 200 ] && [ "$status_after_review" = 1 ] && [ "$result_after_review" = 2 ]; then
  pass REPORT-07 "强制前置条件下复审通过：文件恢复 status=1、举报单 result=2"
else
  unexpected REPORT-07 "复审通过" "200 status=1 result=2" "$code status=$status_after_review result=$result_after_review"
fi

echo
echo "-- permissions/menu --"
menu_rows=$(psql_q "SELECT count(*) FROM goadmin_menu WHERE uri = '/exam-file-audit'")
perm_rows=$(psql_q "SELECT count(*) FROM goadmin_permissions WHERE slug IN ('system:file:audit:view','system:file:audit')")
if [ "$menu_rows" = 1 ] && [ "$perm_rows" = 2 ]; then pass PERM-01 "审核菜单与两条权限码已入库（menu=$menu_rows perm=$perm_rows）"; else finding PERM-01 文档过期 "菜单/权限种子与实装不一致" "menu=$menu_rows perm=$perm_rows"; fi
if [ -n "${OPERATOR_TOKEN:-}" ]; then
  code=$(call GET "/api/exam-file-audit/pending?page=1&pageSize=1" "$OPERATOR_TOKEN" "")
  if [ "$code" = 403 ]; then pass PERM-02 "operator 无权限访问审核队列返回 403"; else finding PERM-02 假绿 "operator 越权可访问审核队列" "HTTP $code"; fi
else
  pass PERM-02 "无普通管理员账号，跳过 403 抽检"
fi

echo
echo "-- cache/degrade --"
code=$(call GET /datum/file/tree "" "")
if [ "$code" = 200 ]; then pass CACHE-01 "文件树匿名可读 200"; else unexpected CACHE-01 "文件树" 200 "$code"; fi
code=$(call GET /datum/user/rank "" "")
if [ "$code" = 200 ]; then pass CACHE-02 "排行榜匿名可读 200"; else unexpected CACHE-02 "排行榜" 200 "$code"; fi
rank_ttl=$(redis_cli TTL "$HTTP_PREFIX:datum:rank-state")
tree_ttl=$(redis_cli TTL "$HTTP_PREFIX:datum:tree-state")
if [ "$rank_ttl" -gt 3600 ] && [ "$tree_ttl" -gt 3600 ]; then
  pass CACHE-03 "rank-state/tree-state 哈希缓存 TTL≈24h（rank=$rank_ttl tree=$tree_ttl）"
else
  finding CACHE-03 文档过期 "树/排行缓存键缺失或 TTL 异常" "rank=$rank_ttl tree=$tree_ttl"
fi
if [ "$STOP_REDIS" != 1 ]; then
  echo "SKIP  CACHE-04~08 Redis 停机降级抽检（默认跳过；加 --stop-redis 启用，会短暂停止 $REDIS_CONTAINER）"
else
  docker stop "$REDIS_CONTAINER" >/dev/null 2>&1 && REDIS_STOPPED=1
  code=$(call GET /datum/user/rank "" "")
  if [ "$code" = 503 ]; then pass CACHE-04 "Redis 停机后排行榜 503（零降级，与文档一致）"; else finding CACHE-04 文档过期 "Redis 停机后排行未返回 503" "HTTP $code"; fi
  code=$(call GET /datum/file/tree "" "")
  if [ "$code" = 503 ]; then pass CACHE-05 "Redis 停机后文件树 503（零降级，与文档一致）"; else finding CACHE-05 文档过期 "Redis 停机后文件树未返回 503" "HTTP $code"; fi
  code=$(call GET /datum/user/captchaImage "" "")
  if [ "$code" = 503 ]; then pass CACHE-06 "Redis 停机后验证码 503（无降级）"; else finding CACHE-06 文档过期 "Redis 停机后验证码未返回 503" "HTTP $code"; fi
  code=$(call GET "/api/exam-file-audit/pending?page=1&pageSize=1" "$ADMIN_TOKEN" "")
  if [ "$code" = 500 ] || [ "$code" = 503 ]; then pass CACHE-07 "Redis 停机后管理端鉴权失败（HTTP $code，无降级）"; else unexpected CACHE-07 "Redis 停机后管理端鉴权" "500/503" "$code"; fi
  docker start "$REDIS_CONTAINER" >/dev/null 2>&1
  REDIS_STOPPED=0
  for _ in $(seq 1 40); do
    [ "$(redis_cli PING 2>/dev/null)" = "PONG" ] && break
    sleep 0.3
  done
  code=$(call GET /datum/user/rank "" "")
  if [ "$code" = 200 ]; then pass CACHE-08 "Redis 恢复后排行榜自动恢复 200"; else unexpected CACHE-08 "Redis 恢复后排行榜" 200 "$code"; fi
fi

echo
echo "-- desktop contract probes --"
probe_ok() { # ID PATH TOKEN
  local code
  code=$(call GET "$2" "$3" "")
  if [ "$code" -ge 200 ] && [ "$code" -lt 300 ]; then pass "$1" "端点存在：GET $2"; else unexpected "$1" "端点 GET $2" "2xx" "$code"; fi
}
probe_ok CONTRACT-01 /datum/user/captchaImage ""
probe_ok CONTRACT-02 "/datum/file/list?page=1&pageSize=5" "$ALICE_TOKEN"
probe_ok CONTRACT-03 /datum/file/tree "$ALICE_TOKEN"
probe_ok CONTRACT-04 /datum/user/rank "$ALICE_TOKEN"
probe_ok CONTRACT-05 "/datum/ebook/list?page=1&pageSize=5" "$ALICE_TOKEN"
probe_ok CONTRACT-06 "/datum/bookmark/list?page=1&pageSize=5" "$ALICE_TOKEN"
probe_ok CONTRACT-07 "/datum/notification/list?page=1&pageSize=5" "$ALICE_TOKEN"
probe_ok CONTRACT-08 "/datum/desktop/download/list/$ALICE_ID" "$ALICE_TOKEN"
probe_ok CONTRACT-09 /datum/desktop/user/profile "$ALICE_TOKEN"
probe_ok CONTRACT-10 /datum/desktop/favorite/list/$ALICE_ID "$ALICE_TOKEN"
probe_ok CONTRACT-11 /datum/user/getInfo "$ALICE_TOKEN"
probe_ok CONTRACT-12 /system/notification/user/popup "$ALICE_TOKEN"

probe_missing() { # ID PATH
  local code
  code=$(call GET "$2" "$ADMIN_TOKEN" "")
  if [ "$code" = 404 ]; then expected_missing "$1" "后端未实现：GET $2" "$code"; else unexpected "$1" "端点 GET $2" 404 "$code"; fi
}
probe_missing MISS-01 /common/upload
probe_missing MISS-02 /api/monitor/cache
probe_missing MISS-03 /api/profile
probe_missing MISS-04 /datum/file/approvePendingByUser/1
probe_missing MISS-05 /datum/security/list

echo
echo "-- static claims --"
generated_count=$(find "$ROOT_DIR/k_admin/internal/kadmin/generated" -mindepth 1 -maxdepth 1 -type d | wc -l)
if [ "$generated_count" = 14 ]; then
  finding STAT-01 文档过期 "generated 目录实为 $generated_count 个（registry 注册 13 个；文档写 9 个）" "find generated -maxdepth 1 -type d = $generated_count"
else
  pass STAT-01 "generated 模块数量=$generated_count"
fi
file_favorite=$(find "$ROOT_DIR/k_admin/internal/kadmin/generated" -maxdepth 1 -type d -name file_favorite | wc -l)
if [ "$file_favorite" = 0 ]; then finding STAT-02 未实现 "generated/file_favorite 仍不存在（清单 #18 准确）" "find ... -name file_favorite = 0"; else pass STAT-02 "generated/file_favorite 已存在"; fi
swagger_routes=$(grep -rh "@Router" "$ROOT_DIR/k_admin/internal/kadmin/swagger_datum.go" | sed -E 's/.*@Router[[:space:]]+//' | awk '{print $1" "$2}' | sort -u | wc -l)
if [ "$swagger_routes" = 77 ]; then pass STAT-03 "swagger_datum.go 端点注释=77"; else finding STAT-03 文档过期 "swagger_datum.go 实际 $swagger_routes 条（文档写 77）" "unique @Router = $swagger_routes"; fi
exam_tests=$(grep -rl "exam-file-audit" "$ROOT_DIR/k_admin" --include='*_test.go' | wc -l)
if [ "$exam_tests" = 0 ]; then finding STAT-04 未实现 "审核工作台无任何自动化测试" "grep -rl exam-file-audit --include=*_test.go = 0"; else pass STAT-04 "审核工作台测试文件=$exam_tests"; fi
if grep -q "go test ./internal/kadmin/..." "$ROOT_DIR/.github/workflows/ci.yml" && ! grep -q "KADMIN_TEST_LIVE_URL" "$ROOT_DIR/.github/workflows/ci.yml"; then
  finding STAT-05 假绿 "CI 只跑默认单测，不会执行需要 KADMIN_TEST_LIVE_URL 的真库回归" "ci.yml: go test 无 live 环境变量"
else
  pass STAT-05 "CI 测试入口检查通过"
fi
if ! grep -q "proxy_cache" "$ROOT_DIR/deploy/nginx.conf.template"; then pass STAT-06 "边缘 nginx 无 proxy_cache（CDN 未实现，与文档一致）"; else finding STAT-06 文档过期 "nginx 已出现 proxy_cache，文档仍称无缓存" "grep proxy_cache 命中"; fi
view_lines=$(wc -l < "$ROOT_DIR/k_admin/admin-web/apps/web-antd/src/views/kadmin/components/FileAuditView.vue")
if [ "$view_lines" -gt 1000 ]; then pass STAT-07 "admin-web FileAuditView.vue 实装（$view_lines 行）"; else finding STAT-07 未实现 "审核页面缺失或过短" "lines=$view_lines"; fi
if [ -f "$ROOT_DIR/k_admin/sql/etl_users.sh" ] && [ -f "$ROOT_DIR/k_admin/sql/etl_bookmarks.sh" ]; then
  finding STAT-08 未实现 "ETL 仅 users/bookmarks 两段脚本，10 张表迁移未完成" "k_admin/sql/etl_users.sh, etl_bookmarks.sh 存在"
else
  finding STAT-08 未实现 "ETL 脚本缺失" "etl_users.sh/etl_bookmarks.sh 未找到"
fi
if [ "$SKIP_MANIFEST" = 1 ]; then
  echo "SKIP  STAT-09 minio/minio 公网镜像探测（--skip-manifest）"
elif ! command -v timeout >/dev/null 2>&1; then
  echo "SKIP  STAT-09 当前 shell 无 timeout，跳过公网镜像探测"
elif timeout 25 docker manifest inspect minio/minio:latest >/dev/null 2>&1; then
  pass STAT-09 "minio/minio:latest 公网仍可解析"
else
  finding STAT-09 文档过期 "minio/minio:latest 已无法从公网解析，compose/README 的启动方式失效" "docker manifest inspect minio/minio:latest 失败（本机使用 cgr.dev/chainguard/minio 重打标签）"
fi

echo
echo "-- outcome --"
echo "verified=$COUNT_VERIFIED stale_doc=$COUNT_STALE missing=$COUNT_MISSING fake_green=$COUNT_FAKE expected_missing=$COUNT_EXPECTED_MISSING script_errors=$COUNT_ERROR"
echo "note: FIND 行是核查结论，不是脚本故障；ERROR 行才表示环境/断言异常。"
echo "note: 清理只删数据库行；MinIO 对象保留在本地一次性桶中，可 docker compose down -v 清空。"
if [ "$COUNT_ERROR" -gt 0 ]; then exit 1; fi
exit 0

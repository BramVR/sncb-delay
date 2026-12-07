#!/usr/bin/env bash
# Drive the real sncb-delay binary in an isolated run dir. Run from the repo root.
#   sncb.sh build | doctor | replay [-group RE] | scenarios [RE] | seed-points | offline ARGS... | live ARGS... | store | clean
# Run dir: $VERIFY_RUN, default ${TMPDIR:-/tmp}/verify-sncb-delay. Evidence: $VERIFY_RUN/evidence.
# offline and live refuse --store: the run's store is always $VERIFY_RUN/store.
set -euo pipefail

RUN=${VERIFY_RUN:-${TMPDIR:-/tmp}/verify-sncb-delay}
RUN=${RUN%/}
[ -n "$RUN" ] || { echo "sncb.sh: VERIFY_RUN must not be /" >&2; exit 2; }
BIN=$RUN/bin/sncb-delay
STORE=$RUN/store
EVIDENCE=$RUN/evidence
SKILL=.claude/skills/verify-sncb-delay
# Nobody listens on port 9: every iRail and Infrabel request fails with "proxyconnect".
DEAD_PROXY=http://127.0.0.1:9
OFFLINE_ENV=(HTTPS_PROXY="$DEAD_PROXY" HTTP_PROXY="$DEAD_PROXY" https_proxy="$DEAD_PROXY" http_proxy="$DEAD_PROXY" NO_PROXY= no_proxy=)

die() { echo "sncb.sh: $*" >&2; exit 2; }
grep -qs 'module github.com/BramVR/sncb-delay' go.mod || die "run from the sncb-delay repo root"

# Commit plus a digest of uncommitted Go changes, untracked Go files included.
stamp() {
  local digest
  digest=$( {
    git diff HEAD -- '*.go' go.mod
    git ls-files --others --exclude-standard -- '*.go'
    git ls-files --others --exclude-standard -z -- '*.go' | xargs -0 cat
  } | git hash-object --stdin)
  echo "$(git rev-parse HEAD) ${digest:0:12}"
}

# run MODE ARGS...: the binary with an isolated store and home; stdout and exit code saved as evidence.
run() {
  local mode=$1; shift
  [ -x "$BIN" ] || die "no binary; run: $SKILL/sncb.sh build"
  local arg
  for arg in "$@"; do
    case $arg in --store | --store=*) die "--store would leave the run's store; sncb.sh sets SNCB_DELAY_STORE=$STORE" ;; esac
  done
  mkdir -p "$EVIDENCE" "$RUN/home"
  local n; n=$(find "$EVIDENCE" -maxdepth 1 -name '[0-9]*' | wc -l | tr -d ' ')
  local out; out=$(printf '%s/%03d-%s-%s.txt' "$EVIDENCE" $((n + 1)) "$mode" "${1:-none}")
  local env=(SNCB_DELAY_STORE="$STORE" HOME="$RUN/home" XDG_DATA_HOME="$RUN/home")
  [ "$mode" = live ] || env+=("${OFFLINE_ENV[@]}")
  local code=0
  { printf '$ sncb-delay'; printf ' %q' "$@"; printf '\n# mode %s, store %s, build %s\n' "$mode" "$STORE" "$(cat "$RUN/bin/stamp")"; } >"$out"
  env "${env[@]}" "$BIN" "$@" >"$out.stdout" || code=$?
  { echo "exit $code"; cat "$out.stdout"; } >>"$out"
  rm "$out.stdout"
  tail -n +3 "$out"
  echo "evidence: $out" >&2
  return "$code"
}

case ${1:-} in
  build)
    mkdir -p "$RUN/bin"
    go build -o "$BIN" .
    stamp >"$RUN/bin/stamp"
    echo "built $BIN at $(cat "$RUN/bin/stamp")"
    ;;
  doctor)
    ok=1
    if [ -x "$BIN" ]; then echo "binary: $BIN"; else echo "binary: missing (build)"; ok=0; fi
    if [ -f "$RUN/bin/stamp" ] && [ "$(cat "$RUN/bin/stamp")" = "$(stamp)" ]; then echo "build: matches the checkout"; else echo "build: stale or unknown (build)"; ok=0; fi
    if [ "$ok" = 1 ]; then
      if "$BIN" --help >/dev/null; then echo "help: exit 0"; else echo "help: failed"; ok=0; fi
    fi
    if [ "$ok" = 1 ]; then
      # ingest --yesterday downloads the operational points first, so a blocked network shows at once.
      mkdir -p "$RUN/home"
      blocked=$(env SNCB_DELAY_STORE="$RUN/doctor-store" HOME="$RUN/home" "${OFFLINE_ENV[@]}" "$BIN" ingest --yesterday || true)
      rm -rf "${RUN:?}/doctor-store"
      case $blocked in *proxyconnect*) echo "offline mode: network blocked" ;; *) echo "offline mode: NOT blocked: $blocked"; ok=0 ;; esac
    fi
    echo "store: $STORE ($(find "$STORE/days" -name '*.json.gz' 2>/dev/null | wc -l | tr -d ' ') day files)"
    echo "evidence: $EVIDENCE"
    [ "$ok" = 1 ] || exit 1
    ;;
  replay)
    [ -x "$BIN" ] || die "no binary; run: $SKILL/sncb.sh build"
    [ $# -eq 1 ] || { [ $# -eq 3 ] && [ "$2" = -group ]; } || die "usage: sncb.sh replay [-group REGEXP]"
    mkdir -p "$EVIDENCE"
    go run "./$SKILL/replay" -bin "$BIN" -out "$(mktemp -d "$EVIDENCE/replay-$(date +%Y%m%dT%H%M%S).XXXX")" "${@:2}"
    ;;
  scenarios)
    # Recorded golden steps: group/step, hermetic|http|store-dump, argv. Take routes from here.
    go run "./$SKILL/replay" -list -group "${2:-}"
    ;;
  seed-points)
    # The store's points.json as the golden "cached" group recorded it, so ingest --file needs no network.
    mkdir -p "$STORE"
    sed -n '/^== points.json$/,$p' internal/sncb/testdata/golden/cached/store.out | tail -n +2 | sed '$d' >"$STORE/points.json"
    echo "seeded $STORE/points.json"
    ;;
  offline | live)
    run "$@"
    ;;
  store)
    [ -d "$STORE" ] || { echo "no store at $STORE"; exit 0; }
    # The travel log's mode and the profiles: read commands must create neither.
    if [ ! -e "$STORE/sncb-delay.db" ]; then echo "no sncb-delay.db"
    elif [ -n "$(find "$STORE/sncb-delay.db" -perm 600)" ]; then echo "sncb-delay.db mode 0600"
    else echo "sncb-delay.db mode NOT 0600"; fi
    echo "profiles: $(find "$STORE/profiles" -name '*.json' -exec basename {} \; 2>/dev/null | sort | paste -sd ' ' -)"
    # Per day file: its start, and a digest of its content without ingestedAt (equal digests, equal data).
    for f in "$STORE"/days/*.json.gz; do
      [ -e "$f" ] || { echo "no day files in $STORE"; break; }
      content=$(gunzip -c "$f")
      digest=$(printf '%s' "$content" | sed 's/"ingestedAt":"[^"]*"//' | git hash-object --stdin)
      printf '%s digest %s %s\n' "$(basename "$f")" "${digest:0:12}" "${content:0:110}"
    done
    ;;
  clean)
    rm -rf "${RUN:?}/bin" "${RUN:?}/store" "${RUN:?}/home" "${RUN:?}/doctor-store"
    echo "removed bin, store, home under $RUN; evidence kept at $EVIDENCE"
    ;;
  *)
    sed -n '2,4p' "$0" | sed 's/^# \{0,1\}//'
    exit 2
    ;;
esac

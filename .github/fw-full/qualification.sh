#!/bin/bash
# 所有命令都从仓库根目录执行。真实 Rex 验收只在维护者的隔离服务上做。
set -euo pipefail
unset REX_SERVER REX_BLOCK FW_REX FW_HOME FW_TASK FW_TASK_ROOT FW_KILL_STEP
export FW_HOST=none FW_E2E_HOST=none
job=$1
out=$2
mkdir -p "$out"
revision=$(git rev-parse --verify HEAD)
printf '%s\n' "$revision"
go version
git --version
sw_vers
uname -m

# 负载过高时让各场地按已有的退出路径自行收场。监视器异常退出也不能变成通过。
FW_HEARTBEAT="$(cd "$out" && pwd)/heartbeat"
export FW_HEARTBEAT
watch_resources() {
  local free disk low=0
  while test -f "$FW_HEARTBEAT"; do
    free=$(memory_pressure | awk '/System-wide memory free percentage/ {print int($NF)}')
    disk=$(df -k "$out" | tail -1 | awk '{print int($4/1048576)}')
    echo "$(date -u +%FT%TZ) free=$free% disk=${disk}GiB" >> "$out/resources.log"
    if [[ -z "$free" || -z "$disk" ]] || (( free < 10 || disk < 3 )); then
      low=$((low+1))
      if (( low >= 3 )); then
        echo "Resource limit reached, finishing active labs" >&2
        rm -f "$FW_HEARTBEAT"
        return 1
      fi
    else
      low=0
    fi
    touch -c "$FW_HEARTBEAT"
    sleep 5
  done
}
touch "$FW_HEARTBEAT"
watch_resources &
watcher=$!
trap 'rm -f "$FW_HEARTBEAT"; wait "$watcher" || true' EXIT

run_group() {
  local pkg=$1 pattern=$2 file="$out/$3.log"
  # Match kill labs to their reference. Each lab launches several real
  # subprocesses. Busy labs additionally run two churners during stop.
  local workers=4
  case "$job" in
    reference|busy|kill-short-*|kill-long-*) workers=2 ;;
  esac
  go test -count=1 -timeout 320m -parallel "$workers" -v "$pkg" -run "$pattern" | tee "$file"
  grep -q '^--- PASS: Test' "$file"
  if grep -q '^--- SKIP: Test' "$file"; then
    echo 'A selected top-level test was skipped' >&2
    exit 1
  fi
}

case "$job" in
  reference)
    go test -tags fwtest -count=1 -v ./cmd/fw -run '^TestLateResultsLeaveTimeForProgress$' | tee "$out/pacing.log"
    grep -q '^--- PASS: TestLateResultsLeaveTimeForProgress ' "$out/pacing.log"
    run_group ./cmd/fw '^TestUnresolvedRequestDefersOnlyItsNotification$' notification
    run_group ./internal/gate '^TestThirdNotificationCannotOfferThirdTurn$' attempts
    run_group ./internal/proc '^TestLeaderCompletionIsFinal$' exited
    run_group ./internal/e2e '^TestLateKnockDuringDispute$' dispute
    run_group ./internal/e2e '^TestThirdNotificationAfterTwoSilentTurns$' silent
    export FW_KILL_REV="$revision" FW_KILL_EXPORT="$out"
    run_group ./internal/e2e '^TestReferenceIsNotSmaller$' reference
    for door in claude codex; do
      for long in true false; do test -s "$out/$door-$long.json"; done
    done
    ;;
  kill-short-*|kill-long-*)
    [[ "$job" =~ ^kill-(short|long)-(claude|codex)(-([1-9][0-9]*))?$ ]] || exit 2
    route=${BASH_REMATCH[1]}
    door=${BASH_REMATCH[2]}
    part=${BASH_REMATCH[4]:-}
    name=TestKillEverywhere
    count=${FW_SHORT_PARTS:-2}
    if [[ "$route" == long ]]; then
      name=TestKillLongWay
      count=${FW_LONG_PARTS:-5}
    fi
    if [[ -n "$part" ]]; then
      export FW_KILL_REV="$revision" FW_KILL_IMPORT="$RUNNER_TEMP/reference"
      export FW_KILL_PART="$part/$count" FW_KILL_REPORT="$out/part.json"
    fi
    export FW_KILL_ALL=1
    run_group ./internal/e2e "^$name$/^$door$" kills
    grep -q "^    --- PASS: $name/$door " "$out/kills.log"
    ;;
  busy)
    export FW_BUSY=300
    run_group ./internal/e2e '^TestBusy(Check|BothKilled|Stop|ClientKilled)$' busy
    ;;
  recovery)
    run_group ./internal/e2e '^Test(ReferenceIsNotSmaller|OnlyTheListIsSpared|ListProblemsAreSaid|ListEntryCoversOnePlace|KillMustHitTheListedSpot|KillWhile.*|Killed(BeforeExclusiveRename|JudgeLeavesNoQuery|PairLeavesNoQuery|WaiterLeavesNoSlip|WakeLeavesNoQuery|WhileClaimingTheMailbox))$' recovery
    ;;
  sessions)
    FW_FUZZ=20000 run_group ./cmd/fw '^TestSessionModel$' model
    FW_FUZZ=2000 run_group ./cmd/fw '^TestSessionFuzzesTheProgram$' program
    ;;
  mutants)
    export FW_MUTANTS=1
    run_group ./internal/gate '^TestMutants$' gate
    run_group ./cmd/fw '^Test(SessionChecksCatchMistakes|OuterMutants)$' sessions
    run_group ./internal/e2e '^TestRuntimeMutants$' runtime
    ;;
  features)
    # Supplemental short feedback. The full suite and race job still run.
    export GOFLAGS="-p=1" GORACE="atexit_sleep_ms=0"
    status=0
    for pkg in agreement atlas channel design exercise flow issue lesson notice project report seat; do
      file="$out/$pkg.log"
      if ! go test -race -v -count=1 -timeout 20m -parallel 2 "./internal/$pkg" | tee "$file"; then status=1; fi
      if ! grep -q '^--- PASS: Test' "$file" || grep -q '^--- SKIP: Test' "$file"; then status=1; fi
    done
    file="$out/journeys.log"
    if ! go test -race -v -count=1 -timeout 30m -parallel 2 ./internal/e2e -run '^Test(Discuss|Investigate|Approved)'; then
      status=1
    fi > "$file" 2>&1
    cat "$file"
    for name in DiscussProject DiscussSegments DiscussSignDesign InvestigateAndFollow InvestigateIssueCannotAuthorizeWork ApprovedNeon ApprovedFolder; do
      if ! grep -q "^--- PASS: Test$name " "$file"; then status=1; fi
    done
    if grep -q '^--- SKIP: Test' "$file"; then status=1; fi
    if (( status )); then exit 1; fi
    ;;
  race|race-*)
    # Each group keeps the original per-command deadline and all subtests.
    export GOFLAGS="-p=1" GORACE="atexit_sleep_ms=0"
    python3 -B .github/fw-full/race.py "$job" "$out" "$revision"
    ;;
  repeat-[1-5])
    for shard in 1 2 3 4 5; do
      python3 .github/fw-full/suite.py run . "$out/parts/$shard" "$shard" 5
    done
    python3 .github/fw-full/suite.py sum . "$out/parts" "$out/summary" "$revision" 5
    ;;
  *) echo "Unknown job $job" >&2; exit 2 ;;
esac

test -f "$FW_HEARTBEAT"
rm "$FW_HEARTBEAT"
wait "$watcher"
trap - EXIT

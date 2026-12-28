#!/bin/bash
# 在装好 Rex 的 Mac 上，从仓库根目录执行。用例各起一个临时服务。
set -euo pipefail
: "${FW_REX:?set FW_REX to the absolute path to the Rex executable}"
[[ "$FW_REX" = /* && -x "$FW_REX" ]]
unset REX_SERVER REX_BLOCK FW_TEST_FORCE_REX FW_OVERLAY FW_HOME FW_TASK FW_TASK_ROOT
export FW_E2E_HOST=rex
out=${1:?specify an output directory}
mkdir -p "$out"
failed=0
python3 -B .github/fw-full/check_install.py 2>&1 | tee "$out/install.log" || failed=1
run_rex() {
  local name=$1 count=$2 pattern=$3 file="$out/$1.log"
  if ! go test -v -count=1 -parallel 2 -timeout 35m ./internal/e2e -run "$pattern" 2>&1 | tee "$file"; then
    failed=1
  fi
  if [[ $(grep -c '^--- PASS: Test' "$file" || true) != "$count" ]] || grep -qE '^[[:space:]]*--- SKIP: Test' "$file"; then
    echo "$name did not pass all $count tests" >&2
    failed=1
  fi
}
FW_TEST_FORCE_REX=1 run_rex writes 2 '^(TestUnwritableIsSaid|TestEarlyExitDoesNotBlameAnOlderLine)$/^(座位登记|守护登记|座位登记，话只在屏幕上|守护登记，话只在屏幕上|claude|codex)$'
run_rex seats 10 '^Test(HealthyClientReopened|HealthyWhileJudgeAway|P02ClientDiesAtStart|P02SeatCannotRegister|P02UnreadableSeatOwnerStopsAtOnce|GuardOutputIsKeptPerRole|03ClientCrashes|20HoldThenResume|FindLetterIsStampedWhenPressed|15PaneClosedThenFound)$'
FW_TEST_FORCE_REX=1 run_rex find 7 '^Test(ResumeAfterTheClientDiedOpensYours|FindWhileStoppedSaysItIsThereAndWhyItStopped|FindSaysWhatTheOldJudgeIsDoing|ClientReopensHaveATotal|FindSaysWhyTheClientIsNotReopened|ClientReopensWithProgressKeepGoing|FindAfterFailedStopSaysWhatIsLeft)$'
run_rex panes 12 '^Test(ClosingMeansPauseWhateverTheUndo|15EverythingClosed|15PausedStaysPaused|26ClosePanes|26ReopenDev|P14MergeRightAfterClosingDev|P08ReopenDevWhileBusy|ClosedPaneSaysWhatToType|PanesRexWouldNotRunAgain|CrashedRunIsNotYourClosing|StopNeedsNoPane|P17TabMovedToAnotherSession)$'
run_rex recovery 3 '^Test(KilledWhileWaking|KilledJudgeLeavesNoRexQuery|RestoredPaneWaitsPastRunDeadline)$'
run_rex journeys 20 '^Test(Discuss|Investigate|Approved)'
run_rex exclusive 3 '^Test(BenchUndo|TwoStopsAtOnceBothAskYouToLook|RecountAfterStopLeavesNoPaneUnsaid)$'
exit "$failed"

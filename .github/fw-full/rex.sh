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
  local name=$1 count=$2 nested=$3 pattern=$4 file="$out/$1.log"
  if ! go test -v -count=1 -parallel 2 -timeout 35m ./internal/e2e -run "$pattern" 2>&1 | tee "$file"; then
    failed=1
  fi
  # Go can report PASS for a parent when its selected subtests never ran.
  if [[ $(grep -c '^--- PASS: Test' "$file" || true) != "$count" ||
        $(grep -cE '^[[:space:]]+--- PASS: Test' "$file" || true) != "$nested" ]] ||
     grep -qE '^[[:space:]]*--- SKIP: Test' "$file"; then
    echo "$name expected $count passing tests and $nested passing subtests, with no skips" >&2
    failed=1
  fi
}
FW_TEST_FORCE_REX=1 run_rex writes 2 14 '^(TestUnwritableIsSaid|TestEarlyExitDoesNotBlameAnOlderLine)$/^(座位登记|守护登记|座位登记，话只在屏幕上|守护登记，话只在屏幕上|claude|codex)$'
run_rex seats 10 28 '^Test(HealthyClientReopened|HealthyWhileJudgeAway|P02ClientDiesAtStart|P02SeatCannotRegister|P02UnreadableSeatOwnerStopsAtOnce|GuardOutputIsKeptPerRole|03ClientCrashes|20HoldThenResume|FindLetterIsStampedWhenPressed|15PaneClosedThenFound)$'
FW_TEST_FORCE_REX=1 run_rex find 7 14 '^Test(ResumeAfterTheClientDiedOpensYours|FindWhileStoppedSaysItIsThereAndWhyItStopped|FindSaysWhatTheOldJudgeIsDoing|ClientReopensHaveATotal|FindSaysWhyTheClientIsNotReopened|ClientReopensWithProgressKeepGoing|FindAfterFailedStopSaysWhatIsLeft)$'
run_rex panes 12 56 '^Test(ClosingMeansPauseWhateverTheUndo|15EverythingClosed|15PausedStaysPaused|26ClosePanes|26ReopenDev|P14MergeRightAfterClosingDev|P08ReopenDevWhileBusy|ClosedPaneSaysWhatToType|PanesRexWouldNotRunAgain|CrashedRunIsNotYourClosing|StopNeedsNoPane|P17TabMovedToAnotherSession)$'
run_rex recovery 4 17 '^Test(LateJobCleanupDetails|KilledWhileWaking|KilledJudgeLeavesNoRexQuery|RestoredPaneWaitsPastRunDeadline)$'
run_rex notifications 6 12 '^Test(02KilledAfterKnock|02KilledAfterKnockThenNoDoor|LateKnockDuringDispute|ThirdNotificationAfterTwoSilentTurns|33NoReceipt|DeliveryTracksUnreadFiles)$'
run_rex journeys 21 4 '^Test(Discuss|Investigate|Approved)'
run_rex exclusive 3 2 '^Test(BenchUndo|TwoStopsAtOnceBothAskYouToLook|RecountAfterStopLeavesNoPaneUnsaid)$'
# The headless suite skips these Rex branches inside otherwise passing tests.
run_rex identity 3 13 '^Test(StaleIdentitySaysSo|CopiedCommandLineDoesNotStart|PaneIsKnownWithoutItsReceipt)$'
run_rex restarts 21 82 '^Test(08HalfTypedLine|27KilledTooEarly|27RestartRex|NewPaneIsNotMistakenForAStranger|NewPaneImmediateShutdown|NewPaneNeedsExplicitFind|OldAddressInTheRegistration|OnlyOpenReadsTheEnvironment|OwnTerminalIsLeftAlone|P10HooksDoNotWaitForAbsentJudge|P15ManyWakeAtOnce|PaneNeedsNoAnswerFromRex|PaneSaysWhichReceiptItWaitedFor|PaneWaitingWhenTheTaskStops|PaneWaitsForItsReceipt|PauseWakesByItsOwnRecord|RexCommandOutlivesItsCaller|StopDoesNotQueueBehindAStuckWake|StoppedTaskStaysStoppedWhenRexReturns|TaskUsesTheServerItWasOpenedOn|WhichRexProgramIsUsed)$'
run_rex waiters 2 2 '^Test(OnlyLatestWaiterSurvives|P05WaitersDoNotPileUp)$/^claude$'
run_rex addresses 1 22 '^TestStopAndReleaseAreNotStoppedByTheAddress$/.+/.+/^rex$'
run_rex stop 1 69 '^TestEveryWayToStop$/.+/_rex$'
exit "$failed"

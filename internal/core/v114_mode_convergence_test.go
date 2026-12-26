package core

import "testing"

func TestV114_CanonicalModeAndTransitions(t *testing.T) {
	// CanonicalMode
	for in, want := range map[string]string{
		"plan":    "plan",
		"build":   "build",
		"default": "build",
		"yolo":    "build",
		"":        "build",
		"loop":    "loop",
		"goal":    "loop",
		"bogus":   "",
	} {
		if got := CanonicalMode(in); got != want {
			t.Errorf("CanonicalMode(%q) = %q, want %q", in, got, want)
		}
	}

	// Build ↔ Loop preserves Ask/Auto and never widens boundary
	for _, saved := range []PermissionLevel{PermAsk, PermAuto} {
		rmLoop, err := ResolveModeTransition("loop", saved, "workspace", true)
		if err != nil {
			t.Fatalf("loop transition err: %v", err)
		}
		if rmLoop.CanonicalMode != "loop" || rmLoop.SavedApproval != saved || rmLoop.EffectiveApproval != saved || rmLoop.Profile.Boundary != "workspace" || rmLoop.Profile.Verifier != VerifierCheckJudge {
			t.Fatalf("unexpected loop transition for saved=%s: %+v", saved, rmLoop)
		}
		rmBuild, err := ResolveModeTransition("build", rmLoop.SavedApproval, "workspace", false)
		if err != nil {
			t.Fatalf("build transition err: %v", err)
		}
		if rmBuild.CanonicalMode != "build" || rmBuild.SavedApproval != saved || rmBuild.EffectiveApproval != saved || rmBuild.Profile.Workflow != WorkflowOnce || rmBuild.Profile.Verifier != VerifierNone {
			t.Fatalf("unexpected build transition for saved=%s: %+v", saved, rmBuild)
		}
	}

	// Plan overrides saved Auto to ReadOnly, restores Auto when leaving Plan
	rmPlan, err := ResolveModeTransition("plan", PermAuto, "global", false)
	if err != nil {
		t.Fatal(err)
	}
	if rmPlan.CanonicalMode != "plan" || rmPlan.SavedApproval != PermAuto || rmPlan.EffectiveApproval != PermReadOnly || rmPlan.Profile.Permission != PermReadOnly {
		t.Fatalf("Plan must force read-only while saving auto: %+v", rmPlan)
	}
	rmBack, err := ResolveModeTransition("build", rmPlan.SavedApproval, "global", false)
	if err != nil {
		t.Fatal(err)
	}
	if rmBack.EffectiveApproval != PermAuto {
		t.Fatalf("leaving Plan must restore saved auto, got %s", rmBack.EffectiveApproval)
	}

	// Legacy aliases: default -> Build(Ask), yolo -> Build(Auto), goal -> Loop(legacy self/check)
	rmDef, _ := ResolveModeTransition("default", PermAuto, "workspace", false)
	if rmDef.CanonicalMode != "build" || rmDef.SavedApproval != PermAsk || rmDef.EffectiveApproval != PermAsk {
		t.Fatalf("default alias mismatch: %+v", rmDef)
	}
	rmYolo, _ := ResolveModeTransition("yolo", PermAsk, "workspace", false)
	if rmYolo.CanonicalMode != "build" || rmYolo.SavedApproval != PermAuto || rmYolo.EffectiveApproval != PermAuto {
		t.Fatalf("yolo alias mismatch: %+v", rmYolo)
	}
	rmGoal, _ := ResolveModeTransition("goal", PermAsk, "workspace", false)
	if rmGoal.CanonicalMode != "loop" || !rmGoal.LegacyGoal || rmGoal.SavedApproval != PermAsk || rmGoal.Profile.Verifier != VerifierSelf {
		t.Fatalf("goal alias must stay legacy self without silent escalation/judge upgrade: %+v", rmGoal)
	}
	rmGoalCheck, _ := ResolveModeTransition("goal", PermAsk, "workspace", true)
	if !rmGoalCheck.LegacyGoal || rmGoalCheck.Profile.Verifier != VerifierCheck {
		t.Fatalf("goal alias with check must stay VerifierCheck: %+v", rmGoalCheck)
	}

	// Invalid mode rejected
	if _, err := ResolveModeTransition("badmode", PermAsk, "workspace", false); err == nil {
		t.Fatal("invalid mode must return error")
	}

	// ExpandModePreset("build")
	bp, err := ExpandModePreset("build", "workspace", false)
	if err != nil || bp.Permission != PermAsk || bp.Workflow != WorkflowOnce || bp.Verifier != VerifierNone {
		t.Fatalf("ExpandModePreset(build) mismatch: %+v err=%v", bp, err)
	}
}

func TestV114_LoopRoundsDefaultAndCap(t *testing.T) {
	if got := NormalizeLoopRounds(0); got != 5 {
		t.Fatalf("default loop rounds must be 5, got %d", got)
	}
	if got := NormalizeLoopRounds(-1); got != 5 {
		t.Fatalf("negative loop rounds must default to 5, got %d", got)
	}
	for _, n := range []int{1, 3, 5, 8, 12, 20} {
		if got := NormalizeLoopRounds(n); got != n {
			t.Fatalf("NormalizeLoopRounds(%d) = %d", n, got)
		}
	}
	if got := NormalizeLoopRounds(25); got != 20 {
		t.Fatalf("loop rounds cap must be 20, got %d", got)
	}
}

func TestV114_FullApprovalLevelAndTransitions(t *testing.T) {
	for _, raw := range []string{"full", "FULL", "full-auto", "full_auto"} {
		lvl, ok := ParsePermissionLevel(raw)
		if !ok || lvl != PermFull {
			t.Fatalf("ParsePermissionLevel(%q) = (%q, %v), want (full, true)", raw, lvl, ok)
		}
	}
	rmPlan, err := ResolveModeTransition("plan", PermFull, "global", false)
	if err != nil {
		t.Fatal(err)
	}
	if rmPlan.SavedApproval != PermFull || rmPlan.EffectiveApproval != PermReadOnly {
		t.Fatalf("Plan must preserve saved Full while enforcing read-only: %+v", rmPlan)
	}
	rmLoop, err := ResolveModeTransition("loop", rmPlan.SavedApproval, "global", true)
	if err != nil {
		t.Fatal(err)
	}
	if rmLoop.SavedApproval != PermFull || rmLoop.EffectiveApproval != PermFull {
		t.Fatalf("leaving Plan to Loop must restore Full: %+v", rmLoop)
	}
}

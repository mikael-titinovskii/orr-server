package app

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func executeCommand(t *testing.T, args ...string) error {
	t.Helper()
	var output bytes.Buffer
	root := newRootCommand(&output)
	root.SetOut(&output)
	root.SetErr(&output)
	root.SetArgs(args)
	return root.Execute()
}

func executeForOutput(t *testing.T, args ...string) string {
	t.Helper()
	var output bytes.Buffer
	root := newRootCommand(&output)
	root.SetOut(&output)
	root.SetErr(&output)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		t.Fatalf("orr %s: %v", strings.Join(args, " "), err)
	}
	return output.String()
}

func TestVersionIsReportedIdenticallyByCommandAndFlag(t *testing.T) {
	want := "orr " + Version + "\n"
	for _, args := range [][]string{{"version"}, {"--version"}, {"-v"}} {
		if got := executeForOutput(t, args...); got != want {
			t.Errorf("orr %s = %q, want %q", strings.Join(args, " "), got, want)
		}
	}
}

func TestUnknownCommandIsRejected(t *testing.T) {
	err := executeCommand(t, "not-a-command")
	if err == nil || !strings.Contains(err.Error(), `unknown command "not-a-command"`) {
		t.Fatalf("unknown command error = %v", err)
	}
}

// TestRootCommandsAreTheOperatorSet pins the intended surface: a hosted service
// needs only `serve`, `user` and `version`. No completion and none of the
// removed local-client commands may come back.
func TestRootCommandsAreTheOperatorSet(t *testing.T) {
	var got []string
	for _, cmd := range newRootCommand(io.Discard).Commands() {
		got = append(got, cmd.Name())
	}
	for _, name := range []string{"serve", "user", "version"} {
		if !containsString(got, name) {
			t.Errorf("root command %q is missing; have %v", name, got)
		}
	}
	for _, name := range []string{"completion", "providers", "reset", "upgrade", "integrate", "models", "guardrails", "help"} {
		if containsString(got, name) && name != "help" {
			t.Errorf("root command %q should be gone; have %v", name, got)
		}
	}
}

func TestDotEnvCommandsOfferPreferEnvFileFlag(t *testing.T) {
	root := newRootCommand(io.Discard)
	for _, path := range [][]string{{"serve"}, {"user", "add"}, {"user", "passwd"}, {"user", "remove"}, {"user", "list"}} {
		cmd, _, err := root.Find(path)
		if err != nil {
			t.Fatalf("find %v: %v", path, err)
		}
		if cmd.Flags().Lookup("prefer-env-file") == nil {
			t.Errorf("%s does not offer --prefer-env-file", strings.Join(path, " "))
		}
	}
}

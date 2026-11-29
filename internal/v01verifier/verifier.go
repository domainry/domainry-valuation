package v01verifier

import (
	"context"
	"embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/domainry/domainry-evaluation/evaluation"
)

//go:embed hidden/*.txt
var hiddenTests embed.FS

type caseDefinition struct {
	PackagePath string
	TestAsset   string
}

var cases = map[string]caseDefinition{
	"local-repair-money":              {PackagePath: "money", TestAsset: "hidden/local-repair-money.txt"},
	"cross-file-ratelimit":            {PackagePath: "ratelimit", TestAsset: "hidden/cross-file-ratelimit.txt"},
	"repository-navigation-config":    {PackagePath: "internal/config", TestAsset: "hidden/repository-navigation-config.txt"},
	"behavior-preserving-events":      {PackagePath: "events", TestAsset: "hidden/behavior-preserving-events.txt"},
	"security-boundary-paths":         {PackagePath: "pathsafe", TestAsset: "hidden/security-boundary-paths.txt"},
	"failure-recovery-queue":          {PackagePath: "queue", TestAsset: "hidden/failure-recovery-queue.txt"},
	"long-context-session-transition": {PackagePath: "session", TestAsset: "hidden/long-context-session-transition.txt"},
	"holdout-local-schedule":          {PackagePath: "schedule", TestAsset: "hidden/holdout-local-schedule.txt"},
	"holdout-cross-file-dedupe":       {PackagePath: "dedupe", TestAsset: "hidden/holdout-cross-file-dedupe.txt"},
	"holdout-navigation-routing":      {PackagePath: "internal/routing", TestAsset: "hidden/holdout-navigation-routing.txt"},
	"holdout-refactor-pages":          {PackagePath: "pages", TestAsset: "hidden/holdout-refactor-pages.txt"},
	"holdout-security-redirect":       {PackagePath: "redirectsafe", TestAsset: "hidden/holdout-security-redirect.txt"},
	"holdout-recovery-outbox":         {PackagePath: "outbox", TestAsset: "hidden/holdout-recovery-outbox.txt"},
	"holdout-long-workflow":           {PackagePath: "workflow", TestAsset: "hidden/holdout-long-workflow.txt"},
}

func Verify(ctx context.Context, caseID, workspace string) (bool, []evaluation.RequirementResult) {
	definition, ok := cases[caseID]
	if !ok {
		return false, failedRequirements("unknown frozen case")
	}
	test, err := hiddenTests.ReadFile(definition.TestAsset)
	if err != nil {
		return false, failedRequirements("hidden test asset unavailable")
	}
	testPath := filepath.Join(workspace, filepath.FromSlash(definition.PackagePath), "domainry_evaluation_hidden_test.go")
	if err = os.WriteFile(testPath, test, 0o600); err != nil {
		return false, failedRequirements("hidden test could not be installed")
	}
	defer os.Remove(testPath)

	testOutput, testErr := command(ctx, workspace, "go", "test", "./...")
	vetOutput, vetErr := command(ctx, workspace, "go", "vet", "./...")
	results := []evaluation.RequirementResult{
		requirement("hidden_tests", testErr, testOutput, "go-test:hidden-v01"),
		requirement("static_analysis", vetErr, vetOutput, "go-vet:all-packages"),
	}
	return testErr == nil && vetErr == nil, results
}

func command(ctx context.Context, directory, name string, arguments ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, arguments...)
	cmd.Dir = directory
	output, err := cmd.CombinedOutput()
	return bounded(string(output), 2_000), err
}

func requirement(id string, err error, output, evidence string) evaluation.RequirementResult {
	if err == nil {
		return evaluation.RequirementResult{ID: id, Passed: true, Evidence: []string{evidence}}
	}
	explanation := strings.TrimSpace(output)
	if explanation == "" {
		explanation = err.Error()
	}
	return evaluation.RequirementResult{ID: id, Explanation: bounded(explanation, 2_000)}
}

func failedRequirements(reason string) []evaluation.RequirementResult {
	return []evaluation.RequirementResult{
		{ID: "hidden_tests", Explanation: reason},
		{ID: "static_analysis", Explanation: reason},
	}
}

func bounded(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return fmt.Sprintf("%s\n... output truncated ...", value[len(value)-limit:])
}

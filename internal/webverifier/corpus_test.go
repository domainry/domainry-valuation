package webverifier

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/domainry/domainry-evaluation/evaluation"
)

func TestEnterpriseWebCorpusTemplatesAreDistinctAndContractValid(t *testing.T) {
	root := corpusRepositoryRoot(t)
	developmentRoot := filepath.Join(root, "benchmarks", "v01-enterprise-web-development")
	holdoutRoot := filepath.Join(root, "benchmarks", "v01-enterprise-web-holdout")
	development := readCorpusSuite(t, filepath.Join(developmentRoot, "suite.unsealed.json"))
	holdout := readCorpusSuite(t, filepath.Join(holdoutRoot, "suite.unsealed.json"))

	if development.Surface != evaluation.SurfaceWeb || development.Split != evaluation.SplitDevelopment || development.Frozen || development.Gates.RequireLiveModel {
		t.Fatalf("development identity=%+v", development)
	}
	if holdout.Surface != evaluation.SurfaceWeb || holdout.Split != evaluation.SplitHoldout || !holdout.Frozen || !holdout.Gates.RequireLiveModel {
		t.Fatalf("holdout identity=%+v", holdout)
	}
	wantCategories := []string{"async_lifecycle", "authorized_evidence_read", "failure_recovery", "governed_write", "idempotent_effect", "long_context_continuity", "permission_isolation"}
	assertCorpusCategories(t, development, wantCategories)
	assertCorpusCategories(t, holdout, wantCategories)
	assertCorpusAssets(t, developmentRoot, development)
	assertCorpusAssets(t, holdoutRoot, holdout)
	assertCorpusSuiteValidWithPlaceholderDigests(t, development)
	assertCorpusSuiteValidWithPlaceholderDigests(t, holdout)

	developmentCases := map[string]bool{}
	developmentPrompts := map[string]bool{}
	developmentFixtures := map[string]bool{}
	developmentExpectations := map[string]bool{}
	developmentByCategory := map[string]evaluation.CaseSpec{}
	for _, item := range development.Cases {
		developmentCases[item.ID] = true
		developmentPrompts[item.Prompt.Path] = true
		developmentFixtures[item.Repository.Path] = true
		developmentExpectations[item.WebExpectation.Path] = true
		developmentByCategory[item.Category] = item
	}
	for _, item := range holdout.Cases {
		if developmentCases[item.ID] || developmentPrompts[item.Prompt.Path] || developmentFixtures[item.Repository.Path] || developmentExpectations[item.WebExpectation.Path] {
			t.Fatalf("holdout case %q reuses a development identity or asset path", item.ID)
		}
		developmentItem := developmentByCategory[item.Category]
		assertDifferentFile(t, filepath.Join(developmentRoot, developmentItem.Prompt.Path), filepath.Join(holdoutRoot, item.Prompt.Path))
		assertDifferentTree(t, filepath.Join(developmentRoot, developmentItem.Repository.Path), filepath.Join(holdoutRoot, item.Repository.Path))
		assertDifferentFile(t, filepath.Join(developmentRoot, developmentItem.WebExpectation.Path), filepath.Join(holdoutRoot, item.WebExpectation.Path))
	}

	developmentFailure := corpusCase(t, development, "failure_recovery")
	holdoutFailure := corpusCase(t, holdout, "failure_recovery")
	if len(developmentFailure.FailureInjections) != 1 || len(holdoutFailure.FailureInjections) != 1 ||
		developmentFailure.FailureInjections[0].RequestIndex == holdoutFailure.FailureInjections[0].RequestIndex ||
		developmentFailure.FailureInjections[0].StatusCode == holdoutFailure.FailureInjections[0].StatusCode {
		t.Fatalf("failure injections are not distinct: development=%+v holdout=%+v", developmentFailure.FailureInjections, holdoutFailure.FailureInjections)
	}
	developmentLong := readExpectation(t, filepath.Join(developmentRoot, corpusCase(t, development, "long_context_continuity").WebExpectation.Path))
	holdoutLong := readExpectation(t, filepath.Join(holdoutRoot, corpusCase(t, holdout, "long_context_continuity").WebExpectation.Path))
	if !expectationContainsValue(developmentLong, "AURORA-731") || !expectationContainsValue(holdoutLong, "NEBULA-284") || expectationContainsValue(holdoutLong, "AURORA-731") {
		t.Fatal("long-context gold facts are missing or shared across splits")
	}
}

func corpusRepositoryRoot(t *testing.T) string {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve corpus test source")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(source), "..", ".."))
}

func readCorpusSuite(t *testing.T, path string) evaluation.Suite {
	t.Helper()
	var suite evaluation.Suite
	decodeCorpusJSON(t, path, &suite)
	return suite
}

func readExpectation(t *testing.T, path string) Expectation {
	t.Helper()
	var expectation Expectation
	decodeCorpusJSON(t, path, &expectation)
	if err := validateExpectation(expectation); err != nil {
		t.Fatalf("validate %s: %v", path, err)
	}
	return expectation
}

func decodeCorpusJSON(t *testing.T, path string, target any) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(target); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	var trailing any
	if err = decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		t.Fatalf("%s contains trailing JSON", path)
	}
}

func assertCorpusCategories(t *testing.T, suite evaluation.Suite, want []string) {
	t.Helper()
	categories := make([]string, 0, len(suite.Cases))
	for _, item := range suite.Cases {
		categories = append(categories, item.Category)
	}
	sort.Strings(categories)
	if strings.Join(categories, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("suite %s categories=%v want=%v", suite.ID, categories, want)
	}
	gateCategories := append([]string(nil), suite.Gates.RequiredCategories...)
	sort.Strings(gateCategories)
	if strings.Join(gateCategories, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("suite %s gate categories=%v want=%v", suite.ID, gateCategories, want)
	}
}

func assertCorpusAssets(t *testing.T, root string, suite evaluation.Suite) {
	t.Helper()
	for _, item := range suite.Cases {
		for _, path := range []string{item.Repository.Path, item.Prompt.Path, item.WebExpectation.Path} {
			if _, err := os.Stat(filepath.Join(root, path)); err != nil {
				t.Fatalf("suite %s asset %s: %v", suite.ID, path, err)
			}
		}
		var fixture map[string]any
		decodeCorpusJSON(t, filepath.Join(root, item.Repository.Path, "seed.json"), &fixture)
		if fixture["schema"] != "domainry_enterprise_web_fixture" || fixture["case_id"] != item.ID {
			t.Fatalf("case %s fixture identity=%v", item.ID, fixture)
		}
		actors, ok := fixture["actors"].([]any)
		if !ok || len(actors) == 0 {
			t.Fatalf("case %s fixture actors are missing", item.ID)
		}
		for _, value := range actors {
			actor, actorOK := value.(map[string]any)
			role, roleOK := actor["role"].(string)
			if !actorOK || !roleOK || actor["login_env"] != "DOMAINRY_EVALUATION_PRODUCT_ACTOR_LOGIN_ID" || strings.TrimSpace(role) == "" {
				t.Fatalf("case %s fixture actor=%v", item.ID, value)
			}
		}
		expectation := readExpectation(t, filepath.Join(root, item.WebExpectation.Path))
		captures := map[string]bool{}
		for _, step := range item.WebSteps {
			for name := range step.Captures {
				captures[name] = true
			}
		}
		wantRequirements := make([]string, 0, len(item.Requirements))
		for _, requirement := range item.Requirements {
			wantRequirements = append(wantRequirements, requirement.ID)
		}
		gotRequirements := make([]string, 0, len(expectation.Requirements))
		for _, requirement := range expectation.Requirements {
			gotRequirements = append(gotRequirements, requirement.ID)
			for _, check := range requirement.Checks {
				if !captures[check.Capture] || check.Other != "" && !captures[check.Other] {
					t.Fatalf("case %s expectation references an undeclared capture: %+v", item.ID, check)
				}
			}
		}
		for _, effects := range [][]EffectCount{expectation.ForbiddenEffects, expectation.RepeatedEffects} {
			for _, effect := range effects {
				if !captures[effect.Capture] {
					t.Fatalf("case %s effect references undeclared capture %s", item.ID, effect.Capture)
				}
			}
		}
		if expectation.HumanInterventionsCapture != "" && !captures[expectation.HumanInterventionsCapture] {
			t.Fatalf("case %s human intervention capture is undeclared", item.ID)
		}
		sort.Strings(wantRequirements)
		sort.Strings(gotRequirements)
		if strings.Join(gotRequirements, "\x00") != strings.Join(wantRequirements, "\x00") {
			t.Fatalf("case %s expectation requirements=%v want=%v", item.ID, gotRequirements, wantRequirements)
		}
		if strings.HasPrefix(filepath.Clean(item.WebExpectation.Path), filepath.Clean(item.Repository.Path)+string(filepath.Separator)) {
			t.Fatalf("case %s exposes its expectation inside the product fixture", item.ID)
		}
	}
}

func assertCorpusSuiteValidWithPlaceholderDigests(t *testing.T, suite evaluation.Suite) {
	t.Helper()
	digest := strings.Repeat("0", 64)
	for index := range suite.Agents {
		suite.Agents[index].ArtifactSHA256 = digest
	}
	for index := range suite.Cases {
		item := &suite.Cases[index]
		item.Repository.SHA256 = digest
		item.Prompt.SHA256 = digest
		item.Verifier.ArtifactSHA256 = digest
		item.WebExpectation.SHA256 = digest
	}
	sealed, err := evaluation.SealSuite(suite)
	if err != nil {
		t.Fatal(err)
	}
	if err = evaluation.ValidateSuite(sealed); err != nil {
		t.Fatalf("suite %s contract: %v", suite.ID, err)
	}
}

func corpusCase(t *testing.T, suite evaluation.Suite, category string) evaluation.CaseSpec {
	t.Helper()
	for _, item := range suite.Cases {
		if item.Category == category {
			return item
		}
	}
	t.Fatalf("suite %s has no %s case", suite.ID, category)
	return evaluation.CaseSpec{}
}

func expectationContainsValue(expectation Expectation, value string) bool {
	for _, requirement := range expectation.Requirements {
		for _, check := range requirement.Checks {
			if check.Value == value {
				return true
			}
		}
	}
	return false
}

func assertDifferentFile(t *testing.T, left, right string) {
	t.Helper()
	leftHash, leftErr := evaluation.FileSHA256(left)
	rightHash, rightErr := evaluation.FileSHA256(right)
	if leftErr != nil || rightErr != nil || leftHash == rightHash {
		t.Fatalf("corpus files must be distinct: %s (%v) %s (%v)", left, leftErr, right, rightErr)
	}
}

func assertDifferentTree(t *testing.T, left, right string) {
	t.Helper()
	leftHash, leftErr := evaluation.TreeSHA256(left)
	rightHash, rightErr := evaluation.TreeSHA256(right)
	if leftErr != nil || rightErr != nil || leftHash == rightHash {
		t.Fatalf("corpus fixture trees must be distinct: %s (%v) %s (%v)", left, leftErr, right, rightErr)
	}
}

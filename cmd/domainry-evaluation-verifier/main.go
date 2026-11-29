package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/domainry/domainry-evaluation/evaluation"
	"github.com/domainry/domainry-evaluation/internal/v01verifier"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	flags := flag.NewFlagSet("domainry-evaluation-verifier", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	caseID := flags.String("case", "", "frozen V01 case identity")
	if flags.Parse(os.Args[1:]) != nil || flags.NArg() != 0 || strings.TrimSpace(*caseID) == "" {
		os.Exit(2)
	}
	workspace := strings.TrimSpace(os.Getenv("DOMAINRY_EVALUATION_WORKDIR"))
	resultPath := strings.TrimSpace(os.Getenv("DOMAINRY_EVALUATION_VERIFIER_RESULT"))
	if workspace == "" || resultPath == "" {
		os.Exit(2)
	}
	passed, requirements := v01verifier.Verify(ctx, *caseID, workspace)
	result := struct {
		Schema       string                         `json:"schema"`
		Version      int                            `json:"version"`
		Passed       bool                           `json:"passed"`
		Requirements []evaluation.RequirementResult `json:"requirements"`
	}{evaluation.VerifierResultSchema, evaluation.ContractVersion, passed, requirements}
	raw, err := json.Marshal(result)
	if err != nil {
		os.Exit(2)
	}
	file, err := os.OpenFile(resultPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "create verifier result:", err)
		os.Exit(2)
	}
	if _, err = file.Write(raw); err != nil {
		_ = file.Close()
		os.Exit(2)
	}
	if err = file.Close(); err != nil {
		os.Exit(2)
	}
	if !passed {
		os.Exit(1)
	}
}

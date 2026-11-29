package main

import (
	"fmt"
	"os"
	"strconv"

	"github.com/domainry/domainry-evaluation/internal/webverifier"
)

func main() {
	if len(os.Args) != 1 {
		os.Exit(2)
	}
	repetition, err := strconv.Atoi(os.Getenv("DOMAINRY_EVALUATION_REPETITION"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify Enterprise Web case: invalid repetition identity")
		os.Exit(2)
	}
	result, err := webverifier.Run(
		os.Getenv("DOMAINRY_EVALUATION_WEB_EXPECTATION"),
		os.Getenv("DOMAINRY_EVALUATION_WEB_CAPTURES"),
		webverifier.CaptureIdentity{
			CaseID: os.Getenv("DOMAINRY_EVALUATION_CASE_ID"), AgentID: os.Getenv("DOMAINRY_EVALUATION_AGENT_ID"), Repetition: repetition,
		},
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify Enterprise Web case:", err)
		os.Exit(2)
	}
	if err = webverifier.WriteResult(os.Getenv("DOMAINRY_EVALUATION_VERIFIER_RESULT"), result); err != nil {
		fmt.Fprintln(os.Stderr, "write Enterprise Web result:", err)
		os.Exit(2)
	}
	if !result.Passed {
		os.Exit(1)
	}
}

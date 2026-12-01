package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/domainry/domainry-evaluation/evaluation"
	"github.com/domainry/domainry-foundation/telemetry"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	serviceVersion := strings.TrimSpace(os.Getenv("DOMAINRY_EVALUATION_SERVICE_VERSION"))
	if serviceVersion == "" {
		serviceVersion = "dev"
	}
	telemetryConfig, err := telemetry.ConfigFromEnvironment("domainry-evaluation", serviceVersion)
	if err != nil {
		fmt.Fprintln(os.Stderr, "configure telemetry:", err)
		os.Exit(2)
	}
	shutdownTelemetry, err := telemetry.Initialize(ctx, telemetryConfig)
	if err != nil {
		fmt.Fprintln(os.Stderr, "initialize telemetry:", err)
		os.Exit(2)
	}
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	shutdownContext, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err = shutdownTelemetry(shutdownContext); err != nil {
		fmt.Fprintln(os.Stderr, "flush telemetry:", err)
		if code == 0 {
			code = 2
		}
	}
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: domainry-evaluation <seal|preflight|run|score|gate|verify-report> [flags]")
		return 2
	}
	switch args[0] {
	case "seal":
		return sealCommand(args[1:], stdout, stderr)
	case "run":
		return runCommand(ctx, args[1:], stdout, stderr)
	case "preflight":
		return preflightCommand(ctx, args[1:], stdout, stderr)
	case "score":
		return scoreCommand(args[1:], stdout, stderr, false)
	case "gate":
		return scoreCommand(args[1:], stdout, stderr, true)
	case "verify-report":
		return verifyReportCommand(args[1:], stdout, stderr)
	default:
		fmt.Fprintln(stderr, "unknown domainry-evaluation command")
		return 2
	}
}

func preflightCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("preflight", flag.ContinueOnError)
	flags.SetOutput(stderr)
	suitePath := flags.String("suite", "", "sealed suite JSON")
	modelMode := flags.String("model-mode", evaluation.ModelModeRecord, "model traffic mode: live, record, or replay")
	probeModel := flags.Bool("probe-model", false, "verify the credential and frozen model through the read-only model catalog")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *suitePath == "" {
		return 2
	}
	var suite evaluation.Suite
	if err := decodeFile(*suitePath, &suite); err != nil {
		fmt.Fprintln(stderr, "decode suite:", err)
		return 2
	}
	absSuite, err := filepath.Abs(*suitePath)
	if err != nil {
		fmt.Fprintln(stderr, "resolve suite:", err)
		return 2
	}
	if err = evaluation.PreflightSuite(suite, filepath.Dir(absSuite), *modelMode); err != nil {
		fmt.Fprintln(stderr, "preflight suite:", err)
		return 2
	}
	if *probeModel {
		if *modelMode == evaluation.ModelModeReplay {
			fmt.Fprintln(stderr, "preflight model catalog: replay mode does not use a live model credential")
			return 2
		}
		if err = evaluation.ProbeModelCatalog(ctx, suite.Model); err != nil {
			fmt.Fprintln(stderr, "preflight model catalog:", err)
			return 2
		}
	}
	suiteSHA256, err := evaluation.SuiteSHA256(suite)
	if err != nil {
		fmt.Fprintln(stderr, "hash suite:", err)
		return 2
	}
	fmt.Fprintln(stdout, suiteSHA256)
	return 0
}

func verifyReportCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("verify-report", flag.ContinueOnError)
	flags.SetOutput(stderr)
	observationsPath := flags.String("observations", "", "observation JSON")
	reportPath := flags.String("report", "", "report JSON")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *observationsPath == "" || *reportPath == "" {
		return 2
	}
	var observations evaluation.ObservationSuite
	if err := decodeFile(*observationsPath, &observations); err != nil {
		fmt.Fprintln(stderr, "decode observations:", err)
		return 2
	}
	var report evaluation.Report
	if err := decodeFile(*reportPath, &report); err != nil {
		fmt.Fprintln(stderr, "decode report:", err)
		return 2
	}
	if err := evaluation.ValidateReport(report, observations); err != nil {
		fmt.Fprintln(stderr, "verify report:", err)
		return 2
	}
	fmt.Fprintln(stdout, report.EvidenceSHA256)
	return 0
}

func sealCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("seal", flag.ContinueOnError)
	flags.SetOutput(stderr)
	input := flags.String("input", "", "unsealed suite JSON")
	output := flags.String("output", "", "exclusive output path or -")
	modelProfile := flags.String("model-profile", "", "optional model and pricing profile JSON")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *input == "" || *output == "" {
		return 2
	}
	var suite evaluation.Suite
	if err := decodeFile(*input, &suite); err != nil {
		fmt.Fprintln(stderr, "decode suite:", err)
		return 2
	}
	if *modelProfile != "" {
		var profile evaluation.ModelProfile
		if err := decodeFile(*modelProfile, &profile); err != nil {
			fmt.Fprintln(stderr, "decode model profile:", err)
			return 2
		}
		profiled, profileErr := evaluation.ApplyModelProfile(suite, profile)
		if profileErr != nil {
			fmt.Fprintln(stderr, "apply model profile:", profileErr)
			return 2
		}
		suite = profiled
	}
	absInput, err := filepath.Abs(*input)
	if err != nil {
		fmt.Fprintln(stderr, "resolve suite template:", err)
		return 2
	}
	sealed, err := evaluation.FreezeSuiteAssets(suite, filepath.Dir(absInput))
	if err != nil {
		fmt.Fprintln(stderr, "seal suite:", err)
		return 2
	}
	if err = writeJSON(*output, sealed, stdout); err != nil {
		fmt.Fprintln(stderr, "write suite:", err)
		return 2
	}
	return 0
}

func runCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	suitePath := flags.String("suite", "", "sealed suite JSON")
	outputRoot := flags.String("output-root", "", "new isolated artifact directory")
	observationsPath := flags.String("observations", "", "exclusive observation JSON path")
	reportPath := flags.String("report", "", "exclusive report JSON path or -")
	outerSandbox := flags.Bool("outer-sandbox-attested", false, "attest that this process already runs inside the task sandbox")
	modelMode := flags.String("model-mode", evaluation.ModelModeRecord, "model traffic mode: live, record, or replay")
	replayRoot := flags.String("replay-root", "", "prior evaluation artifact root for replay mode")
	monitoringAddress := flags.String("monitoring-address", "", "optional single-listener Monitoring address")
	monitoringToken := flags.String("monitoring-token", "", "service credential for the Monitoring target")
	monitoringRetain := flags.Duration("monitoring-retain", 0, "retain completed run details for this duration")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *suitePath == "" || *outputRoot == "" || *observationsPath == "" || *reportPath == "" {
		return 2
	}
	if (*monitoringAddress == "") != (*monitoringToken == "") || *monitoringRetain < 0 || *monitoringAddress == "" && *monitoringRetain != 0 {
		fmt.Fprintln(stderr, "run monitoring configuration is invalid")
		return 2
	}
	var suite evaluation.Suite
	if err := decodeFile(*suitePath, &suite); err != nil {
		fmt.Fprintln(stderr, "decode suite:", err)
		return 2
	}
	absSuite, err := filepath.Abs(*suitePath)
	if err != nil {
		fmt.Fprintln(stderr, "resolve suite:", err)
		return 2
	}
	var runMonitor *evaluationRunMonitor
	var observer evaluation.RunObserver
	if *monitoringAddress != "" {
		runMonitor, err = openEvaluationRunMonitor(*monitoringAddress, *monitoringToken, strings.TrimSpace(os.Getenv("DOMAINRY_EVALUATION_SERVICE_VERSION")))
		if err != nil {
			fmt.Fprintln(stderr, "start evaluation monitoring:", err)
			return 2
		}
		defer func() { _ = runMonitor.Close(context.Background()) }()
		observer = runMonitor.State()
	}
	observations, err := evaluation.RunSuite(ctx, suite, evaluation.RunOptions{
		BaseDirectory: filepath.Dir(absSuite), OutputDirectory: *outputRoot, OuterSandboxAttested: *outerSandbox,
		ModelMode: *modelMode, ReplayDirectory: *replayRoot, Observer: observer,
	})
	if err != nil {
		fmt.Fprintln(stderr, "run suite:", err)
		return 2
	}
	if err = writeJSON(*observationsPath, observations, stdout); err != nil {
		fmt.Fprintln(stderr, "write observations:", err)
		return 2
	}
	report, err := evaluation.Evaluate(observations)
	if err != nil {
		fmt.Fprintln(stderr, "score observations:", err)
		return 2
	}
	if err = writeJSON(*reportPath, report, stdout); err != nil {
		fmt.Fprintln(stderr, "write report:", err)
		return 2
	}
	code := 0
	if !report.Passed {
		code = 1
	}
	if runMonitor != nil {
		if err = runMonitor.Retain(ctx, *monitoringRetain); err != nil {
			fmt.Fprintln(stderr, "retain evaluation monitoring:", err)
			return 2
		}
	}
	return code
}

func scoreCommand(args []string, stdout, stderr io.Writer, release bool) int {
	name := "score"
	if release {
		name = "gate"
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	input := flags.String("input", "", "observation JSON")
	output := flags.String("output", "-", "exclusive report JSON path or -")
	artifacts := flags.String("artifacts-root", "", "recorded run artifact root (required by gate)")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *input == "" {
		return 2
	}
	if release && strings.TrimSpace(*artifacts) == "" || !release && strings.TrimSpace(*artifacts) != "" {
		return 2
	}
	var observations evaluation.ObservationSuite
	if err := decodeFile(*input, &observations); err != nil {
		fmt.Fprintln(stderr, "decode observations:", err)
		return 2
	}
	var report evaluation.Report
	var err error
	if release {
		report, err = evaluation.GateRelease(observations, *artifacts)
	} else {
		report, err = evaluation.Evaluate(observations)
	}
	if err != nil {
		fmt.Fprintln(stderr, "score observations:", err)
		return 2
	}
	if err = writeJSON(*output, report, stdout); err != nil {
		fmt.Fprintln(stderr, "write report:", err)
		return 2
	}
	if !report.Passed {
		return 1
	}
	return 0
}

func decodeFile(path string, target any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err = decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("JSON document has trailing content")
	}
	return nil
}

func writeJSON(path string, value any, stdout io.Writer) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if path == "-" {
		_, err = stdout.Write(raw)
		return err
	}
	parent := filepath.Dir(path)
	if err = os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = file.Write(raw); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

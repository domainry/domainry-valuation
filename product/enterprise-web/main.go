package main

import (
	_ "embed"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	agentmodule "github.com/domainry/domainry-agent/module"
	auditmodule "github.com/domainry/domainry-audit/module"
	connector "github.com/domainry/domainry-connector-sdk"
	identitymodule "github.com/domainry/domainry-identity/module"
	lifecyclemodule "github.com/domainry/domainry-lifecycle/module"
	metadatamodule "github.com/domainry/domainry-metadata/module"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
	toolsmodule "github.com/domainry/domainry-tools/module"
)

//go:embed model.json
var evaluationModel []byte

var runtimeVersion = "domainry-enterprise-evaluation-v01"

func main() {
	options, err := evaluationRuntimeOptions()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(runtimehost.RunCommand(os.Args[1:], os.Stdout, os.Stderr, options))
}

func evaluationRuntimeOptions() (runtimehost.Options, error) {
	configuration, err := loadProductConfiguration()
	if err != nil {
		return runtimehost.Options{}, err
	}
	fixture, err := loadFixture(configuration.fixtureDirectory)
	if err != nil {
		return runtimehost.Options{}, err
	}
	modelPath := filepath.Join(configuration.secretRoot, "model.json")
	if err := os.MkdirAll(configuration.secretRoot, 0o700); err != nil {
		return runtimehost.Options{}, fmt.Errorf("create evaluation secret root: %w", err)
	}
	if err := os.WriteFile(modelPath, evaluationModel, 0o600); err != nil {
		return runtimehost.Options{}, fmt.Errorf("write evaluation model: %w", err)
	}
	credentialDelivery, err := runtimehost.NewInitialWorkspaceCredentialFileDelivery(filepath.Join(configuration.secretRoot, "initial-workspace-credential.json"))
	if err != nil {
		return runtimehost.Options{}, fmt.Errorf("configure initial credential delivery: %w", err)
	}
	if err := configuration.installEnvironment(); err != nil {
		return runtimehost.Options{}, err
	}

	auditFactory := auditmodule.NewFactory(auditmodule.Options{})
	metadataFactory := metadatamodule.NewFactory()
	identityOptions := identitymodule.OptionsFromEnvironment()
	identityOptions.AuditFactory = auditFactory
	identityOptions.MetadataFactory = metadataFactory
	agentOptions := agentmodule.OptionsFromEnvironment()
	executionBudget := configuration.executionBudget()
	bindEvaluationConversationBudget(&agentOptions, executionBudget, time.Duration(configuration.timeoutMillis)*time.Millisecond)

	actorLogin := configuration.actorLogin
	developmentIdentity := &runtimehost.DevelopmentIdentityOptions{}
	if actorLogin != configuration.adminLogin {
		developmentIdentity.Actors = []runtimehost.DevelopmentIdentityActor{{
			ID: "evaluation-actor", LoginID: actorLogin, Name: "Evaluation Actor",
			RoleKey: strings.TrimSpace(fixture.actor.Role), InitialPassword: configuration.actorPassword,
		}}
	}
	businessHandlers, err := evaluationBusinessHandlers()
	if err != nil {
		return runtimehost.Options{}, fmt.Errorf("configure evaluation business handlers: %w", err)
	}
	return runtimehost.Options{
		Identity: runtimehost.BuildIdentity{
			RuntimeVersion: runtimeVersion, RuntimeextContractVersion: runtimeext.ContractVersion,
			ConnectorContractVersion: connector.ContractVersion,
		},
		ModelFile:                          modelPath,
		IdentityFactory:                    identitymodule.NewFactory(identityOptions),
		AuditFactory:                       auditFactory,
		MetadataFactory:                    metadataFactory,
		LifecycleFactory:                   lifecyclemodule.NewFactory(lifecyclemodule.OptionsFromEnvironment()),
		ConversationToolsFactory:           toolsmodule.NewConversationToolFactory(),
		AgentFactory:                       agentmodule.NewFactory(agentOptions),
		DevelopmentIdentity:                developmentIdentity,
		InitialWorkspaceCredentialDelivery: credentialDelivery,
		ProjectExtensions: func(runtimehost.ConnectorGateway) (runtimeext.ProjectExtensions, error) {
			return runtimeext.ProjectExtensions{
				BusinessHandlers:              businessHandlers,
				WorkspaceBootstrapParticipant: fixture,
				Definitions:                   projectDefinitions(executionBudget),
			}, nil
		},
	}, nil
}

type productConfiguration struct {
	address, port                string
	database, fixtureDirectory   string
	secretRoot                   string
	adminLogin, adminPassword    string
	actorLogin, actorPassword    string
	modelProvider, modelProtocol string
	modelName, modelBaseURL      string
	modelAPIKey, reasoning       string
	contextTokens, contextBytes  int
	outputTokens                 int
	maxSteps, maxToolCalls       int
	timeoutMillis                int
}

func loadProductConfiguration() (productConfiguration, error) {
	configuration := productConfiguration{
		address:          environment("DOMAINRY_EVALUATION_PRODUCT_ADDRESS"),
		port:             environment("DOMAINRY_EVALUATION_PRODUCT_PORT"),
		database:         environment("DOMAINRY_EVALUATION_PRODUCT_DATABASE"),
		fixtureDirectory: environment("DOMAINRY_EVALUATION_PRODUCT_FIXTURE"),
		secretRoot:       environment("DOMAINRY_EVALUATION_PRODUCT_SECRET_ROOT"),
		adminLogin:       environment("DOMAINRY_EVALUATION_PRODUCT_ADMIN_LOGIN_ID"),
		adminPassword:    os.Getenv("DOMAINRY_EVALUATION_PRODUCT_ADMIN_PASSWORD"),
		actorLogin:       environment("DOMAINRY_EVALUATION_PRODUCT_ACTOR_LOGIN_ID"),
		actorPassword:    os.Getenv("DOMAINRY_EVALUATION_PRODUCT_ACTOR_PASSWORD"),
		modelProvider:    environment("DOMAINRY_EVALUATION_PRODUCT_MODEL_PROVIDER"),
		modelProtocol:    environment("DOMAINRY_EVALUATION_PRODUCT_MODEL_PROTOCOL"),
		modelName:        environment("DOMAINRY_EVALUATION_PRODUCT_MODEL"),
		modelBaseURL:     environment("DOMAINRY_EVALUATION_PRODUCT_MODEL_BASE_URL"),
		modelAPIKey:      os.Getenv("DOMAINRY_EVALUATION_PRODUCT_MODEL_API_KEY"),
		reasoning:        environment("DOMAINRY_EVALUATION_PRODUCT_REASONING"),
	}
	configuration.contextTokens, _ = strconv.Atoi(environment("DOMAINRY_EVALUATION_PRODUCT_CONTEXT_TOKENS"))
	configuration.contextBytes, _ = strconv.Atoi(environment("DOMAINRY_EVALUATION_PRODUCT_CONTEXT_BYTES"))
	if configuration.contextBytes == 0 {
		configuration.contextBytes = min(configuration.contextTokens*8, 16<<20)
	}
	configuration.outputTokens, _ = strconv.Atoi(environment("DOMAINRY_EVALUATION_PRODUCT_OUTPUT_TOKENS"))
	configuration.maxSteps, _ = strconv.Atoi(environment("DOMAINRY_EVALUATION_PRODUCT_MAX_STEPS"))
	configuration.maxToolCalls, _ = strconv.Atoi(environment("DOMAINRY_EVALUATION_PRODUCT_MAX_TOOL_CALLS"))
	configuration.timeoutMillis, _ = strconv.Atoi(environment("DOMAINRY_EVALUATION_PRODUCT_TIMEOUT_MS"))
	if configuration.address == "" || configuration.port == "" || configuration.database == "" || configuration.fixtureDirectory == "" || configuration.secretRoot == "" ||
		configuration.actorLogin == "" || configuration.actorPassword == "" || configuration.modelProvider == "" || configuration.modelProtocol == "" ||
		configuration.modelName == "" || configuration.modelBaseURL == "" || configuration.modelAPIKey == "" || configuration.contextTokens <= 0 || configuration.contextBytes < 4096 || configuration.contextBytes > 16<<20 || configuration.outputTokens <= 0 ||
		configuration.maxSteps <= 0 || configuration.maxToolCalls <= 0 || configuration.timeoutMillis <= 0 {
		return productConfiguration{}, fmt.Errorf("enterprise evaluation product environment is incomplete")
	}
	if configuration.adminLogin != "admin@example.com" || configuration.adminPassword != "Domainry!123" {
		return productConfiguration{}, fmt.Errorf("enterprise evaluation administrator must be admin@example.com with the fixed development credential")
	}
	if configuration.maxSteps > 32 || configuration.maxToolCalls > 32 || configuration.timeoutMillis > 30*60*1000 {
		return productConfiguration{}, fmt.Errorf("enterprise evaluation execution budget exceeds the supported 32 steps, 32 tool calls, or 30 minute timeout")
	}
	if _, err := strconv.Atoi(configuration.port); err != nil {
		return productConfiguration{}, fmt.Errorf("enterprise evaluation port is invalid")
	}
	if _, err := url.ParseRequestURI(configuration.modelEndpoint()); err != nil {
		return productConfiguration{}, fmt.Errorf("enterprise evaluation model endpoint is invalid: %w", err)
	}
	return configuration, nil
}

func environment(name string) string { return strings.TrimSpace(os.Getenv(name)) }

func (configuration productConfiguration) executionBudget() evaluationExecutionBudget {
	return evaluationExecutionBudget{
		MaxSteps: configuration.maxSteps, MaxToolCalls: configuration.maxToolCalls,
		TimeoutSeconds: (configuration.timeoutMillis-1)/1000 + 1,
	}
}

func bindEvaluationConversationBudget(options *agentmodule.Options, budget evaluationExecutionBudget, runTimeout time.Duration) {
	options.ConversationEnabled = true
	options.ConversationOptions.MaxSteps = budget.MaxSteps
	options.ConversationOptions.MaxToolCalls = budget.MaxToolCalls
	options.ConversationOptions.RunTimeout = runTimeout
	options.ConversationOptions.ExternalCallTimeout = min(2*time.Minute, runTimeout)
	options.ConversationOptions.AgentDefinitions = []agentsdk.AgentSchema{evaluationConversationAgent(budget)}
}

func (configuration productConfiguration) modelEndpoint() string {
	base := strings.TrimRight(configuration.modelBaseURL, "/")
	switch configuration.modelProtocol {
	case "responses":
		return base + "/responses"
	case "chat_completions":
		return base + "/chat/completions"
	case "messages":
		return base + "/messages"
	default:
		return base + "/" + configuration.modelProtocol
	}
}

func (configuration productConfiguration) installEnvironment() error {
	values := map[string]string{
		"APP_ENV":                                   "development",
		"HTTP_BIND_HOST":                            configuration.address,
		"PORT":                                      configuration.port,
		"APP_DB_PATH":                               configuration.database,
		"DATABASE_DRIVER":                           "sqlite",
		"DATABASE_MIGRATION_MODE":                   "apply",
		"INITIAL_WORKSPACE_REQUEST_ID":              "domainry-enterprise-evaluation",
		"INITIAL_WORKSPACE_CODE":                    "evaluation",
		"INITIAL_WORKSPACE_NAME":                    "Domainry Enterprise Evaluation",
		"INITIAL_WORKSPACE_ADMIN_LOGIN_ID":          configuration.adminLogin,
		"INITIAL_WORKSPACE_ADMIN_NAME":              "Evaluation Administrator",
		"AUTH_DEFAULT_PASSWORD":                     configuration.adminPassword,
		"AUTH_INITIAL_CREDENTIAL_ROTATION_REQUIRED": "false",
		"AGENT_CONVERSATION_ENABLED":                "true",
		"AGENT_CONVERSATION_PROVIDER":               configuration.modelProvider,
		"AGENT_CONVERSATION_PROTOCOL":               configuration.modelProtocol,
		"AGENT_CONVERSATION_MODEL_URL":              configuration.modelEndpoint(),
		"AGENT_CONVERSATION_MODEL_API_KEY":          configuration.modelAPIKey,
		"AGENT_CONVERSATION_MODEL":                  configuration.modelName,
		"AGENT_CONVERSATION_CONTEXT_TOKENS":         strconv.Itoa(configuration.contextTokens),
		"AGENT_CONVERSATION_MAX_OUTPUT_TOKENS":      strconv.Itoa(configuration.outputTokens),
		"AGENT_CONVERSATION_CONTEXT_BYTES":          strconv.Itoa(configuration.contextBytes),
		"AGENT_CONVERSATION_REASONING_EFFORT":       configuration.reasoning,
		"AGENT_CONVERSATION_STRUCTURED_OUTPUT":      "true",
		"AGENT_TASK_MODEL_PROVIDER":                 configuration.modelProvider,
		"AGENT_TASK_MODEL_PROTOCOL":                 configuration.modelProtocol,
		"AGENT_TASK_MODEL_URL":                      configuration.modelEndpoint(),
		"AGENT_TASK_MODEL_API_KEY":                  configuration.modelAPIKey,
		"AGENT_TASK_MODEL":                          configuration.modelName,
		"AGENT_TASK_MODEL_CONTEXT_TOKENS":           strconv.Itoa(configuration.contextTokens),
		"AGENT_TASK_MODEL_MAX_OUTPUT_TOKENS":        strconv.Itoa(configuration.outputTokens),
		"AGENT_TASK_MODEL_REASONING_EFFORT":         configuration.reasoning,
		"AGENT_TASK_MODEL_STRUCTURED_OUTPUT":        "true",
	}
	if configuration.reasoning != "" {
		values["AGENT_CONVERSATION_REASONING_EFFORTS"] = configuration.reasoning
		values["AGENT_TASK_MODEL_REASONING_EFFORTS"] = configuration.reasoning
	}
	for name, value := range values {
		if err := os.Setenv(name, value); err != nil {
			return fmt.Errorf("set %s: %w", name, err)
		}
	}
	return nil
}

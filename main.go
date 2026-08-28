package main

import (
	"bufio"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"text/template"
)

//go:embed default_structure.txt
var defaultStructure string

//go:embed default_structure_hexagonal.txt
var defaultStructureHexagonal string

//go:embed templates/*
var templatesFS embed.FS

type JustGoConfig struct {
	ProjectName     string `json:"projectName"`
	Router          string `json:"router"`
	UseDB           bool   `json:"useDB"`
	DBEngine        string `json:"dbEngine"`
	UseObs          bool   `json:"useObs"`
	Architecture    string `json:"architecture"`
	MessageBroker   string `json:"messageBroker"`
	BrokerBackend   string `json:"brokerBackend"`
	UseWeb          bool   `json:"useWeb"`
	UseConfigSource bool   `json:"useConfigSource"`
	UseESB          bool   `json:"useESB"`
}

func readTemplateContent(router, name string) (string, error) {
	// 1. Try local project templates/<router>/<name>.tmpl
	localRouterPath := filepath.Join("templates", router, name+".tmpl")
	if _, err := os.Stat(localRouterPath); err == nil {
		content, err := os.ReadFile(localRouterPath)
		if err == nil {
			return string(content), nil
		}
	}
	// 2. Try local project templates/<name>.tmpl
	localPath := filepath.Join("templates", name+".tmpl")
	if _, err := os.Stat(localPath); err == nil {
		content, err := os.ReadFile(localPath)
		if err == nil {
			return string(content), nil
		}
	}
	// 3. Try embedded templates/<router>/<name>.tmpl
	embedRouterPath := "templates/" + router + "/" + name + ".tmpl"
	content, err := templatesFS.ReadFile(embedRouterPath)
	if err == nil {
		return string(content), nil
	}
	// 4. Try embedded templates/<name>.tmpl
	embedPath := "templates/" + name + ".tmpl"
	content, err = templatesFS.ReadFile(embedPath)
	if err == nil {
		return string(content), nil
	}

	return "", fmt.Errorf("template not found: %s (router: %s)", name, router)
}

// readStaticAsset resolves a non-templated static asset (e.g. vendored
// third-party files like htmx.min.js) using the same local-then-embedded
// lookup order as readTemplateContent, but returns raw bytes copied
// verbatim instead of being parsed/executed as a Go template.
func readStaticAsset(name string) ([]byte, error) {
	localPath := filepath.Join("templates", name)
	if content, err := os.ReadFile(localPath); err == nil {
		return content, nil
	}
	embedPath := "templates/" + name
	content, err := templatesFS.ReadFile(embedPath)
	if err == nil {
		return content, nil
	}
	return nil, fmt.Errorf("static asset not found: %s", name)
}

func loadProjectConfig(root string) (*JustGoConfig, error) {
	configPath := filepath.Join(root, ".justgo.json")
	content, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	var cfg JustGoConfig
	if err := json.Unmarshal(content, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// loadDomainSpec looks for a local override-pack-owned
// templates/domain_spec.json (relative to the current working directory,
// same as readTemplateContent's local lookups). Returns nil, nil when the
// file doesn't exist so callers fall back to their built-in Standard or
// Hexagonal behavior unchanged.
func loadDomainSpec() (*DomainSpec, error) {
	path := filepath.Join("templates", "domain_spec.json")
	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var spec DomainSpec
	if err := json.Unmarshal(content, &spec); err != nil {
		return nil, fmt.Errorf("invalid templates/domain_spec.json: %w", err)
	}
	return &spec, nil
}

// renderTemplateString executes a small inline text/template string (used
// for domain_spec.json's `dest`/`importLine`/`wireLines` fields) against
// data, returning the rendered result.
func renderTemplateString(tmplStr string, data any) (string, error) {
	t, err := template.New("inline").Parse(tmplStr)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	if err := t.Execute(&out, data); err != nil {
		return "", err
	}
	return out.String(), nil
}

type ProjectConfig struct {
	ProjectName     string
	ModulePath      string
	Router          string
	UseDB           bool
	DBEngine        string
	UseObs          bool
	Architecture    string
	MessageBroker   string
	BrokerBackend   string
	UseWeb          bool
	UseConfigSource bool
	UseESB          bool
	Domains         []string
}

type DomainConfig struct {
	ProjectName     string
	ModulePath      string
	DomainName      string
	DomainCamel     string
	DomainLower     string
	UseDB           bool
	UseWeb          bool
	UseConfigSource bool
	UseESB          bool
}

// DomainSpecLayer is one file an override pack's templates/domain_spec.json
// asks `justgo gen <domain>` to generate: which template renders it and
// where it lands, relative to the project root. Dest is a text/template
// string executed against DomainConfig (e.g. "internal/{{.DomainLower}}/domain/entity/{{.DomainLower}}.go").
type DomainSpecLayer struct {
	ID                   string `json:"id"`
	Template             string `json:"template"`
	Dest                 string `json:"dest"`
	RequiresConfigSource bool   `json:"requiresConfigSource,omitempty"`
	RequiresDB           bool   `json:"requiresDB,omitempty"`
}

// DomainSpecWiring describes how to splice a newly generated domain into the
// project's composition root. ImportLine/WireLines are text/template strings
// executed against domainSpecWiringData (DomainConfig plus RouterVar) and
// fed to the existing injectMarkers, which already walks the whole project
// tree for `// [justgo:imports]`/`// [justgo:wire]` markers regardless of
// which file they live in — so an override pack's own composition-root
// template (e.g. internal/server/router.go) just needs to contain those
// markers wherever it wants a new domain wired in.
type DomainSpecWiring struct {
	ImportLine string   `json:"importLine"`
	WireLines  []string `json:"wireLines"`
}

// DomainSpec is an override pack's replacement for justgo's built-in
// Standard-architecture domain generation: `templates/domain_spec.json`,
// resolved only from a local project override (never embedded — this is
// exclusively an override-pack mechanism). When present, `justgo gen
// <domain>` and `justgo gen <layer> <domain>` generate exactly the layers
// listed here instead of the hardcoded model/repository/usecase/handler
// set, regardless of the project's `architecture` setting.
type DomainSpec struct {
	Layers []DomainSpecLayer `json:"layers"`
	Wiring DomainSpecWiring  `json:"wiring"`
}

// CompositeFromDomain carries one --from= source domain's template data for
// a composite view (see CompositeViewConfig).
type CompositeFromDomain struct {
	Name     string // lowercase domain name, e.g. "billing"
	Camel    string // e.g. "Billing"
	ModelPkg string // aliased model import identifier, e.g. "billingModel"
}

// CompositeViewConfig carries template data for `justgo gen view <name>
// --from=<domains>`: a lightweight package with no model/repository/usecase
// of its own that composes several existing domains' usecases into one page.
type CompositeViewConfig struct {
	ProjectName string
	ModulePath  string
	Name        string // lowercase composite view name, e.g. "dashboard"
	NameCamel   string
	FromDomains []CompositeFromDomain
}

// HexModuleConfig carries per-module template data for the hexagonal
// modular-monolith architecture (see `justgo gen module`).
type HexModuleConfig struct {
	ProjectName   string
	ModulePath    string
	ModuleName    string
	ModuleCamel   string
	UseDB         bool
	DBEngine      string
	MessageBroker string
	BrokerBackend string
}

func main() {
	if len(os.Args) < 2 {
		showHelp()
		return
	}

	subcommand := os.Args[1]
	switch subcommand {
	case "new":
		runNewProjectFlow()
	case "gen":
		if len(os.Args) < 3 {
			fmt.Println("Error: please specify a domain name or a layer. Example:")
			fmt.Println("  justgo gen billing")
			fmt.Println("  justgo gen handler billing Create")
			return
		}
		if os.Args[2] == "module" {
			if len(os.Args) < 4 {
				fmt.Println("Error: please specify a module name. Example:")
				fmt.Println("  justgo gen module billing")
				return
			}
			if len(os.Args) == 4 {
				runGenHexModuleFlow(os.Args[3])
			} else {
				runGranularHexGenFlow(os.Args[3], os.Args[4], os.Args[5:])
			}
		} else if len(os.Args) == 3 {
			runGenModuleFlow(os.Args[2])
		} else {
			runGranularGenFlow(os.Args[2], os.Args[3], os.Args[4:])
		}
	case "agents":
		runAgentsFlow(os.Args[2:])
	case "extract":
		if len(os.Args) < 3 {
			fmt.Println("Error: please specify a module name. Example:")
			fmt.Println("  justgo extract billing")
			return
		}
		runExtractModuleFlow(os.Args[2:])
	default:
		showHelp()
	}
}

func showHelp() {
	fmt.Println("==========================================================")
	fmt.Println("      JustGo CLI - Go Scaffolding & Code Generation Tool  ")
	fmt.Println("==========================================================")
	fmt.Println("\nUsage:")
	fmt.Println("  justgo <command> [arguments]")
	fmt.Println("\nAvailable Commands:")
	fmt.Println("  new                         Interactively scaffold a new Go project layout")
	fmt.Println("  gen <domain>                Generate all layers for a domain module (full code gen)")
	fmt.Println("  gen <layer> <domain>        Generate only a specific layer for a domain module")
	fmt.Println("  gen handler <domain> <act>  Append an endpoint method and register its route")
	fmt.Println("  gen view <domain>           Attach a server-rendered view onto an existing domain (Standard arch + UseWeb)")
	fmt.Println("  gen view <name> --from=..   Compose a multi-domain server-rendered view page")
	fmt.Println("  gen module <name>           Generate a bounded-context module (Hexagonal architecture only)")
	fmt.Println("  gen module <name> <layer>   Generate only a specific layer of an existing module (Hexagonal only)")
	fmt.Println("  gen module <name> handler <act>  Append an endpoint method and register its route (Hexagonal only)")
	fmt.Println("  extract <module>            Experimental: extract a module into a standalone microservice")
	fmt.Println("  agents                      Generate AI agent/harness instructions (AGENTS.md, Claude Skill, Kiro steering)")
	fmt.Println("\nSupported Layers (Standard architecture):")
	fmt.Println("  model, repository, usecase, handler, init, routes, view")
	fmt.Println("\nSupported Layers (Hexagonal architecture, via 'gen module <name> <layer>'):")
	fmt.Println("  public, ports, service, repository, handler, factory, wiring")
	fmt.Println("\nCustom Architecture Overrides:")
	fmt.Println("  If templates/domain_spec.json exists, 'gen <domain>'/'gen <layer> <domain>'")
	fmt.Println("  generate exactly the layers it lists instead of the Standard set above —")
	fmt.Println("  see justgo/README.md's \"Custom Architecture Overrides\" section.")
	fmt.Println("\nHandler Append Options:")
	fmt.Println("  --method=<METHOD>           HTTP Method (e.g. GET, POST, PUT, DELETE) [default: GET]")
	fmt.Println("  --path=<PATH>               Route path [default: /<domain>/<action>]")
	fmt.Println("\nView Options:")
	fmt.Println("  --from=<domains>            Comma-separated source domains for a composite view (e.g. billing,shipping)")
	fmt.Println("\nExtract Options:")
	fmt.Println("  --out=<DIR>                 Target directory [default: ./<module>-service]")
	fmt.Println("\nAgents Options (skip the interactive prompt, e.g. for CI):")
	fmt.Println("  --all                       Generate AGENTS.md, Claude Code Skill, and Kiro steering")
	fmt.Println("  --target=<list>             Comma-separated subset of: agents, skill, kiro")
	fmt.Println("\nExamples:")
	fmt.Println("  justgo new")
	fmt.Println("  justgo gen billing")
	fmt.Println("  justgo gen model billing")
	fmt.Println("  justgo gen handler billing Create --method=POST --path=/api/v1/billing")
	fmt.Println("  justgo gen view billing")
	fmt.Println("  justgo gen view dashboard --from=billing,shipping")
	fmt.Println("  justgo gen module billing")
	fmt.Println("  justgo gen module billing service")
	fmt.Println("  justgo gen module billing handler Create --method=POST --path=/api/v1/billing")
	fmt.Println("  justgo extract billing --out=./billing-service")
	fmt.Println("  justgo agents")
	fmt.Println("  justgo agents --all")
	fmt.Println("  justgo agents --target=agents,skill")
	fmt.Println("\nNote: Mocks are automatically generated using mockgen (run 'make mock' to regenerate).")
	fmt.Println("==========================================================")
}

// defaultDependencies returns the packages justgo installs automatically
// based on the chosen router/DB/observability/messaging options — shared by
// runNewProjectFlow and runExtractModuleFlow so a re-installed dependency
// set never drifts between the two.
func defaultDependencies(router string, useDB bool, dbEngine string, useObs bool, messageBroker, brokerBackend string, useWeb bool) []string {
	var dependencies []string

	dependencies = append(dependencies, "github.com/joho/godotenv")
	if router == "gin" {
		dependencies = append(dependencies, "github.com/gin-gonic/gin")
	} else if router == "fiber" {
		dependencies = append(dependencies, "github.com/gofiber/fiber/v3")
	}

	if useObs {
		dependencies = append(dependencies, "github.com/goleggo/observer@v0.1.4")
	}

	if useWeb {
		dependencies = append(dependencies, "github.com/a-h/templ")
	}

	if useDB {
		switch dbEngine {
		case "postgres":
			dependencies = append(dependencies, "github.com/jackc/pgx/v5")
		case "mysql":
			dependencies = append(dependencies, "github.com/go-sql-driver/mysql")
		case "sqlite":
			dependencies = append(dependencies, "github.com/mattn/go-sqlite3")
		}
	}

	if messageBroker == "watermill" {
		dependencies = append(dependencies, "github.com/ThreeDotsLabs/watermill")
		switch brokerBackend {
		case "rabbitmq":
			dependencies = append(dependencies, "github.com/ThreeDotsLabs/watermill-amqp/v3")
		case "kafka":
			dependencies = append(dependencies, "github.com/ThreeDotsLabs/watermill-kafka/v3")
		}
	}

	return dependencies
}

func runNewProjectFlow() {
	reader := bufio.NewReader(os.Stdin)

	fmt.Println("==================================================")
	fmt.Println("         Welcome to JustGo Project Generator       ")
	fmt.Println("==================================================")

	// 1. Prompt Project Name
	var projectName string
	for {
		fmt.Print("Enter Project Name: ")
		input, _ := reader.ReadString('\n')
		projectName = strings.TrimSpace(input)
		if projectName != "" {
			matched, _ := regexp.MatchString(`^[a-zA-Z0-9-_]+$`, projectName)
			if matched {
				break
			}
			fmt.Println("Invalid project name. Use only alphanumeric characters, hyphens, and underscores.")
		} else {
			fmt.Println("Project name cannot be empty.")
		}
	}

	// 2. Detect System Go Version as default
	defaultGoVer := "1.25.10"
	cmdVer := exec.Command("go", "version")
	if out, err := cmdVer.Output(); err == nil {
		re := regexp.MustCompile(`go([0-9]+\.[0-9]+(\.[0-9]+)?)`)
		matches := re.FindStringSubmatch(string(out))
		if len(matches) > 1 {
			defaultGoVer = matches[1]
		}
	}

	fmt.Printf("Enter Go Version (default: %s): ", defaultGoVer)
	inputVer, _ := reader.ReadString('\n')
	goVersion := strings.TrimSpace(inputVer)
	if goVersion == "" {
		goVersion = defaultGoVer
	}

	// 3. Prompt Router
	var router string
	for {
		fmt.Println("Choose HTTP Router/Framework:")
		fmt.Println("  1. Gin (default)")
		fmt.Println("  2. Fiber v3")
		fmt.Println("  3. Standard Library")
		fmt.Print("Enter choice [1-3]: ")
		inputRouter, _ := reader.ReadString('\n')
		choice := strings.TrimSpace(inputRouter)
		if choice == "" || choice == "1" {
			router = "gin"
			break
		} else if choice == "2" {
			router = "fiber"
			break
		} else if choice == "3" {
			router = "std"
			break
		}
		fmt.Println("Invalid choice. Please enter 1, 2, or 3.")
	}

	// 3.5 Prompt Architecture Style
	var architecture string
	for {
		fmt.Println("Choose Architecture Style:")
		fmt.Println("  1. Standard Clean Architecture (default)")
		fmt.Println("  2. Modular Monolith (Hexagonal)")
		fmt.Print("Enter choice [1-2]: ")
		inputArch, _ := reader.ReadString('\n')
		archChoice := strings.TrimSpace(inputArch)
		if archChoice == "" || archChoice == "1" {
			architecture = "standard"
			break
		} else if archChoice == "2" {
			architecture = "hexagonal"
			break
		}
		fmt.Println("Invalid choice. Please enter 1 or 2.")
	}

	// 4. Prompt Database Scaffolding
	var useDB bool
	var dbEngine string
	fmt.Print("Enable Database Scaffolding? (y/N): ")
	inputDB, _ := reader.ReadString('\n')
	dbChoice := strings.ToLower(strings.TrimSpace(inputDB))
	if dbChoice == "y" || dbChoice == "yes" {
		useDB = true
		for {
			fmt.Println("Choose Database Engine:")
			fmt.Println("  1. PostgreSQL (default)")
			fmt.Println("  2. MySQL")
			fmt.Println("  3. SQLite")
			fmt.Print("Enter choice [1-3]: ")
			inputEngine, _ := reader.ReadString('\n')
			engineChoice := strings.TrimSpace(inputEngine)
			if engineChoice == "" || engineChoice == "1" {
				dbEngine = "postgres"
				break
			} else if engineChoice == "2" {
				dbEngine = "mysql"
				break
			} else if engineChoice == "3" {
				dbEngine = "sqlite"
				break
			}
			fmt.Println("Invalid choice. Please enter 1, 2, or 3.")
		}
	}

	// 4.5 Prompt Observability
	var useObs bool
	fmt.Print("Enable Observability Stack (github.com/goleggo/observer)? (Y/n): ")
	inputObs, _ := reader.ReadString('\n')
	obsChoice := strings.ToLower(strings.TrimSpace(inputObs))
	if obsChoice == "" || obsChoice == "y" || obsChoice == "yes" {
		useObs = true
	}

	// 4.75 Prompt Cross-Module Messaging (hexagonal architecture only)
	var messageBroker string
	var brokerBackend string
	if architecture == "hexagonal" {
		for {
			fmt.Println("Choose Cross-Module Communication:")
			fmt.Println("  1. Direct Synchronous Calls (default)")
			fmt.Println("  2. In-Memory Dispatcher (Go channels)")
			fmt.Println("  3. Watermill (message broker)")
			fmt.Print("Enter choice [1-3]: ")
			inputBroker, _ := reader.ReadString('\n')
			brokerChoice := strings.TrimSpace(inputBroker)
			if brokerChoice == "" || brokerChoice == "1" {
				messageBroker = "direct"
				break
			} else if brokerChoice == "2" {
				messageBroker = "inmemory"
				break
			} else if brokerChoice == "3" {
				messageBroker = "watermill"
				break
			}
			fmt.Println("Invalid choice. Please enter 1, 2, or 3.")
		}

		if messageBroker == "watermill" {
			for {
				fmt.Println("Choose Message Broker:")
				fmt.Println("  1. RabbitMQ (default)")
				fmt.Println("  2. Kafka")
				fmt.Print("Enter choice [1-2]: ")
				inputBackend, _ := reader.ReadString('\n')
				backendChoice := strings.TrimSpace(inputBackend)
				if backendChoice == "" || backendChoice == "1" {
					brokerBackend = "rabbitmq"
					break
				} else if backendChoice == "2" {
					brokerBackend = "kafka"
					break
				}
				fmt.Println("Invalid choice. Please enter 1 or 2.")
			}
		}
	}

	// 4.85 Prompt Server-Rendered UI (Standard Clean Architecture only)
	var useWeb bool
	if architecture == "standard" {
		fmt.Print("Enable Server-Rendered UI (templ + htmx + Tailwind)? (y/N): ")
		inputWeb, _ := reader.ReadString('\n')
		webChoice := strings.ToLower(strings.TrimSpace(inputWeb))
		if webChoice == "y" || webChoice == "yes" {
			useWeb = true
		}
	}

	// 4.9 Prompt Config-File Data Source
	var useConfigSource bool
	fmt.Println("Config Source:")
	fmt.Println("  1. None (default)")
	fmt.Println("  2. Mounted JSON File (e.g. a Kubernetes ConfigMap, read once at startup)")
	fmt.Print("Enter choice [1-2]: ")
	inputConfigSource, _ := reader.ReadString('\n')
	configSourceChoice := strings.TrimSpace(inputConfigSource)
	if configSourceChoice == "2" {
		useConfigSource = true
	}

	// 4.95 Prompt ESB Client Inclusion
	var useESB bool
	fmt.Print("Include ESB (Enterprise Service Bus) client package? (Y/n): ")
	inputESB, _ := reader.ReadString('\n')
	esbChoice := strings.ToLower(strings.TrimSpace(inputESB))
	if esbChoice == "" || esbChoice == "y" || esbChoice == "yes" {
		useESB = true
	}

	// 5. Prompt Dependencies
	fmt.Print("Enter Dependencies (space-separated, e.g. github.com/joho/godotenv): ")
	inputDeps, _ := reader.ReadString('\n')
	depsStr := strings.TrimSpace(inputDeps)
	var dependencies []string
	if depsStr != "" {
		dependencies = strings.Fields(depsStr)
	}

	// Add default packages automatically (router, observability, DB driver, messaging broker)
	dependencies = append(dependencies, defaultDependencies(router, useDB, dbEngine, useObs, messageBroker, brokerBackend, useWeb)...)

	// 6. Confirm Settings
	fmt.Println("\nConfiguration Summary:")
	fmt.Printf("  - Project Name : %s\n", projectName)
	fmt.Printf("  - Go Version   : %s\n", goVersion)
	fmt.Printf("  - HTTP Router  : %s\n", router)
	if architecture == "hexagonal" {
		fmt.Println("  - Architecture : Modular Monolith (Hexagonal)")
	} else {
		fmt.Println("  - Architecture : Standard Clean Architecture")
	}
	if useDB {
		fmt.Printf("  - DB Engine    : %s (sqlc)\n", dbEngine)
	} else {
		fmt.Println("  - DB Scaffolding: Disabled")
	}
	if useObs {
		fmt.Println("  - Observability: Enabled (github.com/goleggo/observer@v0.1.4)")
	} else {
		fmt.Println("  - Observability: Disabled")
	}
	if architecture == "hexagonal" {
		switch messageBroker {
		case "inmemory":
			fmt.Println("  - Messaging    : In-Memory Dispatcher")
		case "watermill":
			fmt.Printf("  - Messaging    : Watermill (%s)\n", brokerBackend)
		default:
			fmt.Println("  - Messaging    : Direct Synchronous Calls")
		}
	}
	if useWeb {
		fmt.Println("  - Server UI    : Enabled (templ + htmx + Tailwind)")
	}
	if useConfigSource {
		fmt.Println("  - Config Source: Mounted JSON File")
	}
	if useESB {
		fmt.Println("  - ESB Client  : Enabled")
	}
	if len(dependencies) > 0 {
		fmt.Printf("  - Dependencies : %s\n", strings.Join(dependencies, ", "))
	} else {
		fmt.Println("  - Dependencies : None")
	}
	fmt.Printf("  - Target Dir   : %s\n", filepath.Join(".", projectName))
	fmt.Print("\nDo you want to generate this project? (Y/n): ")
	confirmInput, _ := reader.ReadString('\n')
	confirm := strings.ToLower(strings.TrimSpace(confirmInput))
	if confirm != "" && confirm != "y" && confirm != "yes" {
		fmt.Println("Generation cancelled.")
		return
	}

	// 7. Generate Project
	fmt.Printf("\nGenerating project '%s'...\n", projectName)
	err := generateProject(projectName, goVersion, router, useDB, dbEngine, useObs, architecture, messageBroker, brokerBackend, useWeb, useConfigSource, useESB, dependencies)
	if err != nil {
		fmt.Printf("Error generating project: %v\n", err)
		return
	}

	fmt.Println("\n==================================================")
	fmt.Printf(" Success! Project '%s' generated successfully.\n", projectName)
	fmt.Println(" Run the following commands to get started:")
	fmt.Printf("   cd %s\n", projectName)
	fmt.Println("   make run")
	if useWeb {
		fmt.Println("\n Server-Rendered UI is enabled. Before building Tailwind styles, run:")
		fmt.Println("   make tailwindcss-install && make css")
	}
	fmt.Println("==================================================")
}

// runGenDomainSpecFlow generates every layer listed in an override pack's
// templates/domain_spec.json for one domain, then wires it up via the
// spec's Wiring section. This is the override-pack analog of
// runGenModuleFlow/runGenHexModuleFlow — same generation model, but the
// file list and wiring call are entirely data-driven instead of hardcoded.
func runGenDomainSpecFlow(spec *DomainSpec, root, modulePath, projectName, router, domainName string, useDB, useConfigSource, useESB bool) {
	fmt.Printf("Detected project '%s' (module: '%s', router: '%s') at: %s\n", projectName, modulePath, router, root)
	fmt.Printf("Generating domain '%s' from templates/domain_spec.json...\n", domainName)

	dcfg := DomainConfig{
		ProjectName:     projectName,
		ModulePath:      modulePath,
		DomainName:      domainName,
		DomainCamel:     toCamelCase(domainName),
		DomainLower:     domainName,
		UseDB:           useDB,
		UseConfigSource: useConfigSource,
		UseESB:          useESB,
	}

	for _, layer := range spec.Layers {
		if layer.RequiresConfigSource && !useConfigSource {
			continue
		}
		if layer.RequiresDB && !useDB {
			continue
		}
		if err := writeDomainSpecLayer(root, router, layer, dcfg); err != nil {
			fmt.Printf("Error generating layer '%s': %v\n", layer.ID, err)
			return
		}
	}

	fmt.Println("Wiring up routes and imports...")
	if err := injectDomainSpecWiring(root, spec.Wiring, router, dcfg); err != nil {
		fmt.Printf("Error wiring up: %v\n", err)
		return
	}

	fmt.Println("Running go mod tidy...")
	cmdTidy := exec.Command("go", "mod", "tidy")
	cmdTidy.Dir = root
	_ = cmdTidy.Run()

	fmt.Println("Done! Domain generated from templates/domain_spec.json and wired up successfully.")
}

// runGranularDomainSpecFlow regenerates a single named layer of an
// already-generated domain_spec.json-driven domain — the override-pack
// analog of runGranularHexGenFlow. Handler-action-append (`gen handler
// <domain> <action>`) is not supported for custom specs in v1: an override
// pack's HTTP layer shape is arbitrary, so there's no safe generic stub to
// append the way appendHandlerEndpoint/appendHexHandlerEndpoint do for
// justgo's two built-in architectures.
func runGranularDomainSpecFlow(spec *DomainSpec, root, modulePath, projectName, router, domainName, layerID string, useDB, useConfigSource, useESB bool) {
	var target *DomainSpecLayer
	for _, l := range spec.Layers {
		if l.ID == layerID {
			target = &l
			break
		}
	}
	if target == nil {
		var ids []string
		for _, l := range spec.Layers {
			ids = append(ids, l.ID)
		}
		fmt.Printf("Error: unknown layer '%s'. Layers defined in templates/domain_spec.json: %s\n", layerID, strings.Join(ids, ", "))
		return
	}
	if target.RequiresConfigSource && !useConfigSource {
		fmt.Printf("Error: layer '%s' requires Config Source to be enabled for this project (UseConfigSource in .justgo.json).\n", layerID)
		return
	}
	if target.RequiresDB && !useDB {
		fmt.Printf("Error: layer '%s' requires Database Scaffolding to be enabled for this project (UseDB in .justgo.json).\n", layerID)
		return
	}

	dcfg := DomainConfig{
		ProjectName:     projectName,
		ModulePath:      modulePath,
		DomainName:      domainName,
		DomainCamel:     toCamelCase(domainName),
		DomainLower:     domainName,
		UseDB:           useDB,
		UseConfigSource: useConfigSource,
		UseESB:          useESB,
	}

	if err := writeDomainSpecLayer(root, router, *target, dcfg); err != nil {
		fmt.Printf("Error generating layer '%s': %v\n", layerID, err)
		return
	}
}

// writeDomainSpecLayer renders one DomainSpecLayer's dest path and template
// content against dcfg and writes the result under root.
func writeDomainSpecLayer(root, router string, layer DomainSpecLayer, dcfg DomainConfig) error {
	destPath, err := renderTemplateString(layer.Dest, dcfg)
	if err != nil {
		return fmt.Errorf("invalid dest template: %w", err)
	}
	tmplContent, err := readTemplateContent(router, layer.Template)
	if err != nil {
		return fmt.Errorf("loading template %s: %w", layer.Template, err)
	}
	fullPath := filepath.Join(root, destPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
		return fmt.Errorf("creating dir for %s: %w", destPath, err)
	}
	if err := writeTemplate(fullPath, tmplContent, dcfg); err != nil {
		return fmt.Errorf("writing %s: %w", destPath, err)
	}
	fmt.Printf("Created: %s\n", destPath)
	return nil
}

// domainSpecWiringData is the template data available to a domain_spec.json
// Wiring section's importLine/wireLines strings: everything in DomainConfig
// plus RouterVar (the local variable name the project's chosen router binds
// its engine/mux to — "r" for gin, "app" for fiber, "mux" for std, matching
// injectCodegenMarkers/injectHexModuleMarkers's convention).
type domainSpecWiringData struct {
	DomainConfig
	RouterVar string
}

// injectDomainSpecWiring renders a domain_spec.json Wiring section for one
// domain and splices it in via the existing injectMarkers — which already
// walks the whole project tree for `// [justgo:imports]`/`// [justgo:wire]`
// markers regardless of file location, so no separate marker-file-lookup
// mechanism is needed here: an override pack's own composition-root
// template just needs to contain those markers.
func injectDomainSpecWiring(root string, wiring DomainSpecWiring, router string, dcfg DomainConfig) error {
	var routerVar string
	switch router {
	case "gin":
		routerVar = "r"
	case "fiber":
		routerVar = "app"
	default:
		routerVar = "mux"
	}
	wd := domainSpecWiringData{DomainConfig: dcfg, RouterVar: routerVar}

	importLine, err := renderTemplateString(wiring.ImportLine, wd)
	if err != nil {
		return fmt.Errorf("invalid wiring.importLine template: %w", err)
	}

	var wireLines []string
	for _, w := range wiring.WireLines {
		rendered, err := renderTemplateString(w, wd)
		if err != nil {
			return fmt.Errorf("invalid wiring.wireLines template: %w", err)
		}
		wireLines = append(wireLines, rendered)
	}

	return injectMarkers(root, []string{importLine}, wireLines)
}

func runGenModuleFlow(domainName string) {
	domainName = strings.ToLower(strings.TrimSpace(domainName))
	if domainName == "" {
		fmt.Println("Error: invalid domain name")
		return
	}

	root, modulePath, projectName, err := detectProjectRoot()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}

	router := "gin" // fallback default
	useDB := false
	useConfigSource := false
	useESB := false
	architecture := "standard"
	if cfg, err := loadProjectConfig(root); err == nil {
		router = cfg.Router
		useDB = cfg.UseDB
		useConfigSource = cfg.UseConfigSource
		useESB = cfg.UseESB
		if cfg.Architecture != "" {
			architecture = cfg.Architecture
		}
	}

	// An override pack's templates/domain_spec.json takes priority over the
	// built-in Standard/Hexagonal choice entirely — see loadDomainSpec.
	spec, err := loadDomainSpec()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	if spec != nil {
		runGenDomainSpecFlow(spec, root, modulePath, projectName, router, domainName, useDB, useConfigSource, useESB)
		return
	}

	if architecture == "hexagonal" {
		fmt.Println("Error: this project uses Modular Monolith (Hexagonal) architecture, not Standard Clean Architecture.")
		fmt.Printf("Use 'justgo gen module %s' instead.\n", domainName)
		return
	}

	fmt.Printf("Detected project '%s' (module: '%s', router: '%s') at: %s\n", projectName, modulePath, router, root)
	fmt.Printf("Generating domain module '%s'...\n", domainName)

	config := DomainConfig{
		ProjectName: projectName,
		ModulePath:  modulePath,
		DomainName:  domainName,
		DomainCamel: toCamelCase(domainName),
		DomainLower: domainName,
		UseDB:       useDB,
	}

	domainDir := filepath.Join(root, "internal", domainName)

	// Create directories
	subDirs := []string{"model", "repository", "usecase", "handler"}
	for _, sub := range subDirs {
		dirPath := filepath.Join(domainDir, sub)
		if err := os.MkdirAll(dirPath, 0755); err != nil {
			fmt.Printf("Error creating directory %s: %v\n", dirPath, err)
			return
		}
	}

	// Write templates
	for _, sub := range subDirs {
		filePath := filepath.Join(domainDir, sub, fmt.Sprintf("%s_%s.go", domainName, sub))
		tmplContent, err := readTemplateContent(router, sub)
		if err != nil {
			fmt.Printf("Error loading %s template: %v\n", sub, err)
			return
		}
		
		t, err := template.New(sub).Parse(tmplContent)
		if err != nil {
			fmt.Printf("Error parsing %s template: %v\n", sub, err)
			return
		}

		f, err := os.Create(filePath)
		if err != nil {
			fmt.Printf("Error creating file %s: %v\n", filePath, err)
			return
		}

		err = t.Execute(f, config)
		f.Close()
		if err != nil {
			fmt.Printf("Error writing file %s: %v\n", filePath, err)
			return
		}
		fmt.Printf("Created: %s\n", filepath.Join("internal", domainName, sub, fmt.Sprintf("%s_%s.go", domainName, sub)))
	}

	// Write root files (init.go and routes.go)
	rootFiles := []string{"init", "routes"}
	for _, rf := range rootFiles {
		filePath := filepath.Join(domainDir, fmt.Sprintf("%s.go", rf))
		tmplContent, err := readTemplateContent(router, rf)
		if err != nil {
			fmt.Printf("Error loading %s template: %v\n", rf, err)
			return
		}
		
		t, err := template.New(rf).Parse(tmplContent)
		if err != nil {
			fmt.Printf("Error parsing %s template: %v\n", rf, err)
			return
		}

		f, err := os.Create(filePath)
		if err != nil {
			fmt.Printf("Error creating file %s: %v\n", filePath, err)
			return
		}

		err = t.Execute(f, config)
		f.Close()
		if err != nil {
			fmt.Printf("Error writing file %s: %v\n", filePath, err)
			return
		}
		fmt.Printf("Created: %s\n", filepath.Join("internal", domainName, fmt.Sprintf("%s.go", rf)))
	}

	// Inject wiring
	fmt.Println("Wiring up routes and imports...")
	if err := injectCodegenMarkers(root, projectName, modulePath, domainName, router); err != nil {
		fmt.Printf("Error wiring up: %v\n", err)
		return
	}

	fmt.Println("Running go mod tidy...")
	cmdTidy := exec.Command("go", "mod", "tidy")
	cmdTidy.Dir = root
	_ = cmdTidy.Run()

	runMockgen(root, modulePath, domainName, config.DomainCamel)

	fmt.Println("Done! Domain module generated and wired up successfully.")
}

const claudeSkillFrontmatter = `---
name: justgo-workflow
description: Use when adding domains, layers, or HTTP endpoints in this justgo-scaffolded project, or touching internal/* generated code, main.go codegen markers, or mocks — explains justgo CLI commands and conventions instead of hand-editing.
---

`

const kiroSteeringFrontmatter = `---
inclusion: always
---

`

// detectExistingDomains scans a project for already-generated domains
// (Standard architecture, `internal/<domain>/`) or bounded-context modules
// (Hexagonal architecture, `modules/<name>/`) so `justgo agents` can list the
// project's current state instead of only generic advice.
func detectExistingDomains(root, architecture string) []string {
	base := "internal"
	if architecture == "hexagonal" {
		base = "modules"
	}

	entries, err := os.ReadDir(filepath.Join(root, base))
	if err != nil {
		return nil
	}

	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if architecture == "hexagonal" {
			names = append(names, e.Name())
			continue
		}
		// Standard: only directories that look like a generated domain
		// (have an init.go), excluding shared internal/ packages like
		// config, webassets, view.
		if _, statErr := os.Stat(filepath.Join(root, base, e.Name(), "init.go")); statErr == nil {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

const (
	agentsGeneratedStart = "<!-- justgo:agents:generated:start -->"
	agentsGeneratedEnd   = "<!-- justgo:agents:generated:end -->"
)

// writeAgentsDoc (re)writes an agent/harness doc (AGENTS.md, Claude Code
// Skill, Kiro steering). The rendered body is wrapped in
// agentsGeneratedStart/agentsGeneratedEnd markers. On a rerun, only the
// content between those markers is replaced — frontmatter and any
// user-added content before/after the markers is left untouched. If a file
// already exists at path without the markers (hand-written, or predates
// this marker scheme), writeAgentsDoc refuses to overwrite it.
func writeAgentsDoc(path, frontmatter, body string, config ProjectConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("failed to create directory for %s: %w", path, err)
	}

	t, err := template.New("agents").Parse(body)
	if err != nil {
		return fmt.Errorf("failed to parse template: %w", err)
	}

	var rendered strings.Builder
	if err := t.Execute(&rendered, config); err != nil {
		return fmt.Errorf("failed to execute template on %s: %w", path, err)
	}
	generatedBlock := agentsGeneratedStart + "\n" + rendered.String() + "\n" + agentsGeneratedEnd

	existing, readErr := os.ReadFile(path)
	if readErr == nil {
		content := string(existing)
		startIdx := strings.Index(content, agentsGeneratedStart)
		endIdx := strings.Index(content, agentsGeneratedEnd)
		if startIdx == -1 || endIdx == -1 || endIdx < startIdx {
			return fmt.Errorf("%s already exists without justgo:agents generated markers — skipping to avoid overwriting hand-written content (delete the file to have justgo regenerate it fully)", path)
		}
		updated := content[:startIdx] + generatedBlock + content[endIdx+len(agentsGeneratedEnd):]
		return os.WriteFile(path, []byte(updated), 0644)
	}

	full := frontmatter + generatedBlock + "\n"
	return os.WriteFile(path, []byte(full), 0644)
}

func runAgentsFlow(extraArgs []string) {
	root, modulePath, projectName, err := detectProjectRoot()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}

	router := "gin"
	useDB := false
	dbEngine := ""
	useObs := false
	architecture := "standard"
	messageBroker := ""
	brokerBackend := ""
	useWeb := false
	useConfigSource := false
	if cfg, err := loadProjectConfig(root); err == nil {
		router = cfg.Router
		useDB = cfg.UseDB
		dbEngine = cfg.DBEngine
		useObs = cfg.UseObs
		if cfg.Architecture != "" {
			architecture = cfg.Architecture
		}
		messageBroker = cfg.MessageBroker
		brokerBackend = cfg.BrokerBackend
		useWeb = cfg.UseWeb
		useConfigSource = cfg.UseConfigSource
	}

	fmt.Printf("Detected project '%s' (module: '%s', router: '%s') at: %s\n", projectName, modulePath, router, root)

	selected := map[string]bool{}
	nonInteractive := false
	for _, arg := range extraArgs {
		switch {
		case arg == "--all":
			nonInteractive = true
			selected["agents"] = true
			selected["skill"] = true
			selected["kiro"] = true
		case strings.HasPrefix(arg, "--target="):
			nonInteractive = true
			for _, part := range strings.Split(strings.TrimPrefix(arg, "--target="), ",") {
				switch strings.TrimSpace(part) {
				case "agents":
					selected["agents"] = true
				case "skill":
					selected["skill"] = true
				case "kiro":
					selected["kiro"] = true
				}
			}
		}
	}

	if !nonInteractive {
		reader := bufio.NewReader(os.Stdin)
		fmt.Println("\nWhich AI agent/harness docs do you want to generate?")
		fmt.Println("  1. AGENTS.md (universal: Claude Code, Codex, Cursor, VS Code, ...)")
		fmt.Println("  2. Claude Code Skill (.claude/skills/justgo-workflow/SKILL.md)")
		fmt.Println("  3. Kiro steering (.kiro/steering/justgo-workflow.md)")
		fmt.Println("  4. All of the above")
		fmt.Print("Enter choice(s), comma-separated [default: 1]: ")
		input, _ := reader.ReadString('\n')
		choice := strings.TrimSpace(input)
		if choice == "" {
			choice = "1"
		}

		for _, part := range strings.Split(choice, ",") {
			switch strings.TrimSpace(part) {
			case "1":
				selected["agents"] = true
			case "2":
				selected["skill"] = true
			case "3":
				selected["kiro"] = true
			case "4":
				selected["agents"] = true
				selected["skill"] = true
				selected["kiro"] = true
			}
		}
	}

	if len(selected) == 0 {
		fmt.Println("No valid choice selected. Nothing generated.")
		return
	}

	body, err := readTemplateContent(router, "agents_body")
	if err != nil {
		fmt.Printf("Error loading agents body template: %v\n", err)
		return
	}

	config := ProjectConfig{
		ProjectName:     projectName,
		ModulePath:      modulePath,
		Router:          router,
		UseDB:           useDB,
		DBEngine:        dbEngine,
		UseObs:          useObs,
		Architecture:    architecture,
		MessageBroker:   messageBroker,
		BrokerBackend:   brokerBackend,
		Domains:         detectExistingDomains(root, architecture),
		UseWeb:          useWeb,
		UseConfigSource: useConfigSource,
	}

	if selected["agents"] {
		path := filepath.Join(root, "AGENTS.md")
		if err := writeAgentsDoc(path, "", body, config); err != nil {
			fmt.Printf("Skipped AGENTS.md: %v\n", err)
		} else {
			fmt.Printf("Wrote: %s\n", path)
		}
	}
	if selected["skill"] {
		path := filepath.Join(root, ".claude", "skills", "justgo-workflow", "SKILL.md")
		if err := writeAgentsDoc(path, claudeSkillFrontmatter, body, config); err != nil {
			fmt.Printf("Skipped Claude Code Skill: %v\n", err)
		} else {
			fmt.Printf("Wrote: %s\n", path)
		}
	}
	if selected["kiro"] {
		path := filepath.Join(root, ".kiro", "steering", "justgo-workflow.md")
		if err := writeAgentsDoc(path, kiroSteeringFrontmatter, body, config); err != nil {
			fmt.Printf("Skipped Kiro steering doc: %v\n", err)
		} else {
			fmt.Printf("Wrote: %s\n", path)
		}
	}

	fmt.Println("Done!")
}

// hexFileSpec maps a hexagonal module's granular layer name to the template
// that renders it and its destination path relative to modules/<name>/.
type hexFileSpec struct {
	layer    string
	tmplName string
	destRel  string
}

// hexModuleFileSpecs is the single source of truth for which files make up a
// hexagonal module — shared by runGenHexModuleFlow (writes all of them) and
// runGranularHexGenFlow (writes just one).
func hexModuleFileSpecs(moduleName string) []hexFileSpec {
	return []hexFileSpec{
		{"public", "hex_public", moduleName + ".go"},
		{"ports", "hex_ports", filepath.Join("internal", "ports", "repository.go")},
		{"service", "hex_service", filepath.Join("internal", "service", moduleName+"_service.go")},
		{"repository", "hex_repository", filepath.Join("internal", "adapter", "repository", moduleName+"_repository.go")},
		{"handler", "hex_handler", filepath.Join("internal", "adapter", "http", moduleName+"_handler.go")},
		{"factory", "hex_factory", filepath.Join("factory", "factory.go")},
		{"wiring", "hex_module", filepath.Join("module", "module.go")},
	}
}

// runGranularHexGenFlow is the Hexagonal-architecture analog of
// runGranularGenFlow: regenerate a single layer file of an already-generated
// module, or (layer == "handler" with an action argument) append a new stub
// endpoint to it, mirroring appendHandlerEndpoint's convention.
func runGranularHexGenFlow(moduleName, layer string, extraArgs []string) {
	moduleName = strings.ToLower(strings.TrimSpace(moduleName))
	layer = strings.ToLower(strings.TrimSpace(layer))
	if moduleName == "" {
		fmt.Println("Error: invalid module name")
		return
	}

	root, modulePath, projectName, err := detectProjectRoot()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}

	cfg, err := loadProjectConfig(root)
	if err != nil {
		fmt.Printf("Error: could not read .justgo.json: %v\n", err)
		return
	}
	if cfg.Architecture != "hexagonal" {
		fmt.Println("Error: this project uses Standard Clean Architecture, not Modular Monolith (Hexagonal).")
		fmt.Printf("Use 'justgo gen %s %s' instead.\n", layer, moduleName)
		return
	}

	moduleDir := filepath.Join(root, "modules", moduleName)
	if _, err := os.Stat(moduleDir); err != nil {
		fmt.Printf("Error: module '%s' not found at %s — run 'justgo gen module %s' first.\n", moduleName, moduleDir, moduleName)
		return
	}

	moduleCamel := toCamelCase(moduleName)

	if layer == "handler" && len(extraArgs) > 0 {
		actionName := extraArgs[0]
		if strings.HasPrefix(actionName, "-") {
			fmt.Println("Error: please specify an endpoint action name. Example: justgo gen module billing handler Create")
			return
		}
		appendHexHandlerEndpoint(root, cfg.Router, moduleName, moduleCamel, actionName, extraArgs[1:])
		return
	}

	var spec *hexFileSpec
	for _, f := range hexModuleFileSpecs(moduleName) {
		if f.layer == layer {
			spec = &f
			break
		}
	}
	if spec == nil {
		fmt.Printf("Error: unknown layer '%s'. Supported layers: public, ports, service, repository, handler, factory, wiring\n", layer)
		return
	}

	config := HexModuleConfig{
		ProjectName:   projectName,
		ModulePath:    modulePath,
		ModuleName:    moduleName,
		ModuleCamel:   moduleCamel,
		UseDB:         cfg.UseDB,
		DBEngine:      cfg.DBEngine,
		MessageBroker: cfg.MessageBroker,
		BrokerBackend: cfg.BrokerBackend,
	}

	tmplContent, err := readTemplateContent(cfg.Router, spec.tmplName)
	if err != nil {
		fmt.Printf("Error loading %s template: %v\n", spec.tmplName, err)
		return
	}
	fullPath := filepath.Join(moduleDir, spec.destRel)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
		fmt.Printf("Error creating dir for %s: %v\n", spec.destRel, err)
		return
	}
	if err := writeTemplate(fullPath, tmplContent, config); err != nil {
		fmt.Printf("Error writing file %s: %v\n", spec.destRel, err)
		return
	}
	fmt.Printf("Generated specific layer '%s' at: %s\n", layer, filepath.Join("modules", moduleName, spec.destRel))

	if layer == "repository" {
		runHexMockgen(root, moduleName)
	}
}

// appendHexHandlerEndpoint appends a new stub HTTP endpoint method to an
// existing hexagonal module's adapter/http handler and wires it into
// module.go's RegisterRoutes, mirroring appendHandlerEndpoint's stub-method
// convention for the Standard architecture (canned response, no invented
// service/port methods — wiring real business logic stays a manual step).
func appendHexHandlerEndpoint(root, router, moduleName, moduleCamel, actionName string, args []string) {
	method := "GET"
	actionLower := strings.ToLower(actionName)
	actionCamel := toCamelCase(actionName)
	path := "/" + moduleName + "/" + actionLower

	for _, arg := range args {
		if strings.HasPrefix(arg, "--method=") {
			method = strings.ToUpper(strings.TrimPrefix(arg, "--method="))
		} else if strings.HasPrefix(arg, "--path=") {
			path = strings.TrimPrefix(arg, "--path=")
		}
	}

	handlerFile := filepath.Join(root, "modules", moduleName, "internal", "adapter", "http", moduleName+"_handler.go")
	moduleFile := filepath.Join(root, "modules", moduleName, "module", "module.go")

	handlerContent, err := os.ReadFile(handlerFile)
	if err != nil {
		fmt.Printf("Error reading handler file (has 'justgo gen module %s' been run?): %v\n", moduleName, err)
		return
	}

	var methodBlock string
	switch router {
	case "gin":
		methodBlock = fmt.Sprintf("\nfunc (h *%sHandler) %s(c *gin.Context) {\n\t// TODO: implement endpoint business logic\n\tc.JSON(stdhttp.StatusOK, gin.H{\"message\": \"implemented %s\"})\n}\n", moduleCamel, actionCamel, actionCamel)
	case "fiber":
		methodBlock = fmt.Sprintf("\nfunc (h *%sHandler) %s(c fiber.Ctx) error {\n\t// TODO: implement endpoint business logic\n\treturn c.JSON(fiber.Map{\"message\": \"implemented %s\"})\n}\n", moduleCamel, actionCamel, actionCamel)
	default: // std
		methodBlock = fmt.Sprintf("\nfunc (h *%sHandler) %s(w stdhttp.ResponseWriter, r *stdhttp.Request) {\n\t// TODO: implement endpoint business logic\n\tw.Header().Set(\"Content-Type\", \"application/json\")\n\tw.Write([]byte(`{\"message\": \"implemented %s\"}`))\n}\n", moduleCamel, actionCamel, actionCamel)
	}

	newHandlerContent := string(handlerContent) + methodBlock
	if err := os.WriteFile(handlerFile, []byte(newHandlerContent), 0644); err != nil {
		fmt.Printf("Error writing handler endpoint method: %v\n", err)
		return
	}
	fmt.Printf("Appended method %s to: %s\n", actionCamel, handlerFile)

	moduleContent, err := os.ReadFile(moduleFile)
	if err != nil {
		fmt.Printf("Error reading module.go: %v\n", err)
		return
	}

	var routeLine string
	switch router {
	case "gin":
		routeLine = fmt.Sprintf("\tr.%s(\"%s\", m.components.Handler.%s)\n\t// [justgo:hexroutes]", strings.ToUpper(method), path, actionCamel)
	case "fiber":
		var methodCall string
		switch strings.ToUpper(method) {
		case "POST":
			methodCall = "Post"
		case "PUT":
			methodCall = "Put"
		case "DELETE":
			methodCall = "Delete"
		default:
			methodCall = "Get"
		}
		routeLine = fmt.Sprintf("\tapp.%s(\"%s\", m.components.Handler.%s)\n\t// [justgo:hexroutes]", methodCall, path, actionCamel)
	default: // std
		routeLine = fmt.Sprintf("\tmux.HandleFunc(\"%s %s\", m.components.Handler.%s)\n\t// [justgo:hexroutes]", strings.ToUpper(method), path, actionCamel)
	}

	moduleStr := string(moduleContent)
	if strings.Contains(moduleStr, "// [justgo:hexroutes]") {
		moduleStr = strings.Replace(moduleStr, "// [justgo:hexroutes]", routeLine, 1)
	} else {
		lastBrace := strings.LastIndex(moduleStr, "}")
		if lastBrace != -1 {
			moduleStr = moduleStr[:lastBrace] + routeLine + "\n" + moduleStr[lastBrace:]
		}
	}

	if err := os.WriteFile(moduleFile, []byte(moduleStr), 0644); err != nil {
		fmt.Printf("Error writing route registration: %v\n", err)
		return
	}
	fmt.Printf("Registered route %s %s in: %s\n", method, path, moduleFile)
}

// runGenHexModuleFlow scaffolds a bounded-context module for the Modular
// Monolith (Hexagonal) architecture: a public API file, a private
// internal/{ports,service,adapter} tree, a factory/ DI wiring package, and a
// module.go wrapper — see justgo/README.md for the full rationale.
func runGenHexModuleFlow(moduleName string) {
	moduleName = strings.ToLower(strings.TrimSpace(moduleName))
	if moduleName == "" {
		fmt.Println("Error: invalid module name")
		return
	}

	root, modulePath, projectName, err := detectProjectRoot()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}

	cfg, err := loadProjectConfig(root)
	if err != nil {
		fmt.Printf("Error: could not read .justgo.json: %v\n", err)
		return
	}
	if cfg.Architecture != "hexagonal" {
		fmt.Println("Error: this project is not using the Modular Monolith (Hexagonal) architecture.")
		fmt.Println("Use 'justgo gen <domain>' instead, or scaffold a new project with Hexagonal architecture via 'justgo new'.")
		return
	}

	router := cfg.Router
	useDB := cfg.UseDB
	messageBroker := cfg.MessageBroker
	moduleCamel := toCamelCase(moduleName)

	fmt.Printf("Detected project '%s' (module: '%s', router: '%s') at: %s\n", projectName, modulePath, router, root)
	fmt.Printf("Generating hexagonal module '%s'...\n", moduleName)

	config := HexModuleConfig{
		ProjectName:   projectName,
		ModulePath:    modulePath,
		ModuleName:    moduleName,
		ModuleCamel:   moduleCamel,
		UseDB:         useDB,
		DBEngine:      cfg.DBEngine,
		MessageBroker: messageBroker,
		BrokerBackend: cfg.BrokerBackend,
	}

	moduleDir := filepath.Join(root, "modules", moduleName)
	subDirs := []string{
		filepath.Join("internal", "ports"),
		filepath.Join("internal", "service"),
		filepath.Join("internal", "adapter", "http"),
		filepath.Join("internal", "adapter", "repository"),
		"factory",
		"module",
		"mocks",
	}
	for _, sub := range subDirs {
		dirPath := filepath.Join(moduleDir, sub)
		if err := os.MkdirAll(dirPath, 0755); err != nil {
			fmt.Printf("Error creating directory %s: %v\n", dirPath, err)
			return
		}
	}

	for _, f := range hexModuleFileSpecs(moduleName) {
		tmplContent, err := readTemplateContent(router, f.tmplName)
		if err != nil {
			fmt.Printf("Error loading %s template: %v\n", f.tmplName, err)
			return
		}
		fullPath := filepath.Join(moduleDir, f.destRel)
		if err := writeTemplate(fullPath, tmplContent, config); err != nil {
			fmt.Printf("Error writing file %s: %v\n", f.destRel, err)
			return
		}
		fmt.Printf("Created: %s\n", filepath.Join("modules", moduleName, f.destRel))
	}

	// DB scaffolding: each module owns its own schema/queries, wired as its
	// own `sql:` entry in the project's sqlc.yaml.
	if useDB {
		dbModuleDir := filepath.Join(root, "db", "modules", moduleName)
		dbQueriesDir := filepath.Join(dbModuleDir, "queries")
		if err := os.MkdirAll(dbQueriesDir, 0755); err != nil {
			fmt.Printf("Error creating db dir: %v\n", err)
			return
		}

		schemaTmpl, err := readTemplateContent(router, "hex_schema")
		if err == nil {
			if err := writeTemplate(filepath.Join(dbModuleDir, "schema.sql"), schemaTmpl, config); err != nil {
				fmt.Printf("Error writing schema: %v\n", err)
				return
			}
			fmt.Printf("Created: %s\n", filepath.Join("db", "modules", moduleName, "schema.sql"))
		}

		queryTmpl, err := readTemplateContent(router, "hex_query")
		if err == nil {
			if err := writeTemplate(filepath.Join(dbQueriesDir, "query.sql"), queryTmpl, config); err != nil {
				fmt.Printf("Error writing query: %v\n", err)
				return
			}
			fmt.Printf("Created: %s\n", filepath.Join("db", "modules", moduleName, "queries", "query.sql"))
		}

		if err := injectSqlcModule(root, moduleName); err != nil {
			fmt.Printf("Warning: failed to wire sqlc.yaml: %v\n", err)
		} else {
			fmt.Println("Wired module into sqlc.yaml")
		}
	}

	fmt.Println("Wiring up routes and imports...")
	if err := injectHexModuleMarkers(root, projectName, modulePath, moduleName, router, useDB, messageBroker); err != nil {
		fmt.Printf("Error wiring up: %v\n", err)
		return
	}

	fmt.Println("Running go mod tidy...")
	cmdTidy := exec.Command("go", "mod", "tidy")
	cmdTidy.Dir = root
	_ = cmdTidy.Run()

	runHexMockgen(root, moduleName)

	fmt.Println("Done! Hexagonal module generated and wired up successfully.")
}

// injectSqlcModule splices a new `sql:` entry for moduleName into the
// project's sqlc.yaml, directly before the `# [justgo:sqlc]` marker (so the
// marker stays available for the next module), matching the same
// insert-before-marker convention used for `// [justgo:routes]`.
func injectSqlcModule(projectRoot, moduleName string) error {
	sqlcPath := filepath.Join(projectRoot, "sqlc.yaml")
	content, err := os.ReadFile(sqlcPath)
	if err != nil {
		return err
	}

	const marker = "# [justgo:sqlc]"
	strContent := string(content)
	if !strings.Contains(strContent, marker) {
		return fmt.Errorf("marker %q not found in sqlc.yaml", marker)
	}

	entry := fmt.Sprintf(`  - schema: "db/modules/%s/schema.sql"
    queries: "db/modules/%s/queries/"
    gen:
      go:
        package: "sqlcgen"
        out: "modules/%s/internal/adapter/repository/sqlcgen"
        sql_package: "database/sql"
        emit_db_tags: true
        emit_interface: true
  %s`, moduleName, moduleName, moduleName, marker)

	updated := strings.Replace(strContent, "  "+marker, entry, 1)
	return os.WriteFile(sqlcPath, []byte(updated), 0644)
}

// runHexMockgen generates a mock for a hexagonal module's outbound
// Repository port, analogous to runMockgen for the standard architecture.
func runHexMockgen(projectRoot, moduleName string) {
	mockgenPath, err := exec.LookPath("mockgen")
	if err != nil {
		// mockgen is not in PATH, skip silently
		return
	}

	mocksDir := filepath.Join(projectRoot, "modules", moduleName, "mocks")
	if err := os.MkdirAll(mocksDir, 0755); err != nil {
		fmt.Printf("Warning: failed to create mocks directory: %v\n", err)
		return
	}

	portsSource := filepath.Join(projectRoot, "modules", moduleName, "internal", "ports", "repository.go")
	if _, err := os.Stat(portsSource); err != nil {
		return
	}

	dest := filepath.Join(mocksDir, "mock_repository.go")
	cmd := exec.Command(mockgenPath,
		"-source="+portsSource,
		"-destination="+dest,
		"-package=mocks",
	)
	cmd.Dir = projectRoot
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Printf("Warning: mockgen repository failed: %s\n", string(out))
	} else {
		fmt.Printf("Generated mock: %s\n", filepath.Join("modules", moduleName, "mocks", "mock_repository.go"))
	}
}

// runExtractModuleFlow is an experimental command that copies a hexagonal
// module out of its parent project into a standalone, independently
// buildable service directory. It does not attempt to resolve dependencies
// on sibling modules — those are flagged for the user to fix by hand.
func runExtractModuleFlow(args []string) {
	moduleName := strings.ToLower(strings.TrimSpace(args[0]))
	if moduleName == "" {
		fmt.Println("Error: invalid module name")
		return
	}

	outDir := "./" + moduleName + "-service"
	for _, arg := range args[1:] {
		if strings.HasPrefix(arg, "--out=") {
			outDir = strings.TrimPrefix(arg, "--out=")
		}
	}

	root, modulePath, projectName, err := detectProjectRoot()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}

	cfg, err := loadProjectConfig(root)
	if err != nil {
		fmt.Printf("Error: could not read .justgo.json: %v\n", err)
		return
	}
	if cfg.Architecture != "hexagonal" {
		fmt.Println("Error: 'extract' is only supported for Modular Monolith (Hexagonal) projects.")
		return
	}

	moduleSrcDir := filepath.Join(root, "modules", moduleName)
	if _, err := os.Stat(moduleSrcDir); err != nil {
		fmt.Printf("Error: module '%s' not found at %s\n", moduleName, moduleSrcDir)
		return
	}

	absOut, err := filepath.Abs(outDir)
	if err != nil {
		fmt.Printf("Error resolving output directory: %v\n", err)
		return
	}
	newModuleName := filepath.Base(absOut)

	if err := os.MkdirAll(absOut, 0755); err != nil {
		fmt.Printf("Error creating output directory: %v\n", err)
		return
	}

	fmt.Printf("Extracting module '%s' from '%s' into '%s' (experimental)...\n", moduleName, projectName, absOut)

	// 1. Copy the module itself, keeping the same modules/<name> relative
	// shape so the internal/ Go-enforced boundary keeps working unmodified.
	if err := copyDir(moduleSrcDir, filepath.Join(absOut, "modules", moduleName)); err != nil {
		fmt.Printf("Error copying module: %v\n", err)
		return
	}

	// 2. Copy shared pkg/ dependencies this module may rely on.
	if cfg.UseDB {
		_ = copyDir(filepath.Join(root, "pkg", "database"), filepath.Join(absOut, "pkg", "database"))
	}
	if cfg.MessageBroker != "" && cfg.MessageBroker != "direct" {
		_ = copyDir(filepath.Join(root, "pkg", "bus"), filepath.Join(absOut, "pkg", "bus"))
	}

	// 3. Copy this module's own DB schema/queries, if any.
	if cfg.UseDB {
		dbModuleSrc := filepath.Join(root, "db", "modules", moduleName)
		if _, err := os.Stat(dbModuleSrc); err == nil {
			_ = copyDir(dbModuleSrc, filepath.Join(absOut, "db", "modules", moduleName))
		}
	}

	// 4. Rewrite import paths from the parent module path to the new one.
	if err := rewriteImports(absOut, modulePath, newModuleName); err != nil {
		fmt.Printf("Error rewriting imports: %v\n", err)
		return
	}

	// 5. Flag any remaining sibling-module imports for manual resolution.
	warnSiblingModuleImports(absOut, newModuleName, moduleName)

	// 6. Re-render project-level scaffolding for the new standalone service.
	projConfig := ProjectConfig{
		ProjectName:   newModuleName,
		ModulePath:    newModuleName,
		Router:        cfg.Router,
		UseDB:         cfg.UseDB,
		DBEngine:      cfg.DBEngine,
		UseObs:        cfg.UseObs,
		Architecture:  "hexagonal",
		MessageBroker: cfg.MessageBroker,
		BrokerBackend: cfg.BrokerBackend,
	}

	configDir := filepath.Join(absOut, "internal", "config")
	if err := os.MkdirAll(configDir, 0755); err == nil {
		if tmpl, err := readTemplateContent(cfg.Router, "config"); err == nil {
			_ = writeTemplate(filepath.Join(configDir, "config.go"), tmpl, projConfig)
		}
		if tmpl, err := readTemplateContent(cfg.Router, "env"); err == nil {
			_ = writeTemplate(filepath.Join(absOut, ".env"), tmpl, projConfig)
		}
	}
	if tmpl, err := readTemplateContent(cfg.Router, "dockerfile"); err == nil {
		_ = writeTemplate(filepath.Join(absOut, "Dockerfile"), tmpl, projConfig)
	}
	if tmpl, err := readTemplateContent(cfg.Router, "docker_compose"); err == nil {
		_ = writeTemplate(filepath.Join(absOut, "docker-compose.yml"), tmpl, projConfig)
	}
	if tmpl, err := readTemplateContent(cfg.Router, "Makefile"); err == nil {
		_ = writeTemplate(filepath.Join(absOut, "Makefile"), tmpl, projConfig)
	}

	newCfg := JustGoConfig{
		ProjectName:   newModuleName,
		Router:        cfg.Router,
		UseDB:         cfg.UseDB,
		DBEngine:      cfg.DBEngine,
		UseObs:        cfg.UseObs,
		Architecture:  "hexagonal",
		MessageBroker: cfg.MessageBroker,
		BrokerBackend: cfg.BrokerBackend,
	}
	if cfgBytes, err := json.MarshalIndent(newCfg, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(absOut, ".justgo.json"), cfgBytes, 0644)
	}

	// 7. Bootstrap cmd/<newModuleName>/main.go from the same hex_main.go
	// template `justgo new` uses, then wire the single module in through the
	// standard marker-injection path — this also means `justgo gen module`
	// keeps working in the extracted repo if more modules are added later.
	cmdDir := filepath.Join(absOut, "cmd", newModuleName)
	if err := os.MkdirAll(cmdDir, 0755); err != nil {
		fmt.Printf("Error creating cmd dir: %v\n", err)
		return
	}
	mainTmpl, err := readTemplateContent(cfg.Router, "hex_main.go")
	if err != nil {
		fmt.Printf("Error loading main.go template: %v\n", err)
		return
	}
	if err := writeTemplate(filepath.Join(cmdDir, "main.go"), mainTmpl, projConfig); err != nil {
		fmt.Printf("Error writing main.go: %v\n", err)
		return
	}
	if err := injectHexModuleMarkers(absOut, newModuleName, newModuleName, moduleName, cfg.Router, cfg.UseDB, cfg.MessageBroker); err != nil {
		fmt.Printf("Error wiring module: %v\n", err)
		return
	}

	// 8. go mod init / get / tidy
	fmt.Println("Initializing Go module...")
	cmdInit := exec.Command("go", "mod", "init", newModuleName)
	cmdInit.Dir = absOut
	if out, err := cmdInit.CombinedOutput(); err != nil {
		fmt.Printf("Error: go mod init failed: %s: %v\n", string(out), err)
		return
	}

	deps := defaultDependencies(cfg.Router, cfg.UseDB, cfg.DBEngine, cfg.UseObs, cfg.MessageBroker, cfg.BrokerBackend, false)
	if len(deps) > 0 {
		fmt.Println("Installing dependencies...")
		for _, dep := range deps {
			fmt.Printf("  go get %s...\n", dep)
			cmdGet := exec.Command("go", "get", dep)
			cmdGet.Dir = absOut
			if out, err := cmdGet.CombinedOutput(); err != nil {
				fmt.Printf("Warning: failed to get %s: %s\n", dep, string(out))
			}
		}
	}

	fmt.Println("Tidying up Go module...")
	cmdTidy := exec.Command("go", "mod", "tidy")
	cmdTidy.Dir = absOut
	_ = cmdTidy.Run()

	fmt.Printf("\nDone (experimental)! Extracted module now lives at: %s\n", absOut)
	fmt.Println("Review the warnings above (if any) for remaining cross-module dependencies before running.")
}

// copyDir recursively copies srcDir into dstDir, creating directories as needed.
func copyDir(srcDir, dstDir string) error {
	return filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relPath, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		dstPath := filepath.Join(dstDir, relPath)

		if info.IsDir() {
			return os.MkdirAll(dstPath, 0755)
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dstPath, content, 0644)
	})
}

// rewriteImports replaces every occurrence of oldModulePath with
// newModuleName across all .go files under dir — a plain string-splice pass
// (consistent with the marker-injection style used elsewhere in justgo)
// rather than a full AST rewrite.
func rewriteImports(dir, oldModulePath, newModuleName string) error {
	if oldModulePath == "" || oldModulePath == newModuleName {
		return nil
	}
	return filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || filepath.Ext(path) != ".go" {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		updated := strings.ReplaceAll(string(content), oldModulePath, newModuleName)
		if updated == string(content) {
			return nil
		}
		return os.WriteFile(path, []byte(updated), 0644)
	})
}

// warnSiblingModuleImports scans the copied code for imports of any other
// modules/<other> package — justgo doesn't track cross-module Go
// dependencies, so these must be resolved by hand.
func warnSiblingModuleImports(dir, newModuleName, extractedModule string) {
	siblingPrefix := newModuleName + "/modules/"
	ownPrefix := newModuleName + "/modules/" + extractedModule
	var found []string

	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || filepath.Ext(path) != ".go" {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, line := range strings.Split(string(content), "\n") {
			if strings.Contains(line, siblingPrefix) && !strings.Contains(line, ownPrefix) {
				found = append(found, fmt.Sprintf("%s: %s", path, strings.TrimSpace(line)))
			}
		}
		return nil
	})

	if len(found) > 0 {
		fmt.Println("\nWarning: the extracted module still imports other module(s) from the parent project.")
		fmt.Println("justgo does not track cross-module Go dependencies — resolve these manually:")
		for _, f := range found {
			fmt.Printf("  %s\n", f)
		}
	}
}

// scaffoldWebUI writes the internal/webassets/ embedded-assets package (CSS
// input, a placeholder output.css so the go:embed build succeeds before
// Tailwind has ever run, and a byte-for-byte vendored copy of htmx.min.js)
// plus the shared internal/view/layout.templ HTML shell — the plumbing the
// UseWeb toggle scaffolds once at `justgo new` time.
func scaffoldWebUI(projectDir string, router string, projConfig ProjectConfig) error {
	staticCSSDir := filepath.Join(projectDir, "internal", "webassets", "static", "css")
	staticJSDir := filepath.Join(projectDir, "internal", "webassets", "static", "js")
	if err := os.MkdirAll(staticCSSDir, 0755); err != nil {
		return fmt.Errorf("failed to create webassets css dir: %w", err)
	}
	if err := os.MkdirAll(staticJSDir, 0755); err != nil {
		return fmt.Errorf("failed to create webassets js dir: %w", err)
	}

	assetsTmpl, err := readTemplateContent(router, "web_assets")
	if err != nil {
		return err
	}
	if err := writeTemplate(filepath.Join(projectDir, "internal", "webassets", "assets.go"), assetsTmpl, projConfig); err != nil {
		return err
	}

	inputCSSTmpl, err := readTemplateContent(router, "web_tailwind_input")
	if err != nil {
		return err
	}
	if err := writeTemplate(filepath.Join(staticCSSDir, "input.css"), inputCSSTmpl, projConfig); err != nil {
		return err
	}

	// Placeholder so //go:embed static/* compiles before `make css` is ever run.
	if err := os.WriteFile(filepath.Join(staticCSSDir, "output.css"), []byte("/* run `make tailwindcss-install && make css` to build this file */\n"), 0644); err != nil {
		return fmt.Errorf("failed to write output.css placeholder: %w", err)
	}

	htmxBytes, err := readStaticAsset("web_htmx.min.js")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(staticJSDir, "htmx.min.js"), htmxBytes, 0644); err != nil {
		return fmt.Errorf("failed to write htmx.min.js: %w", err)
	}

	viewDir := filepath.Join(projectDir, "internal", "view")
	if err := os.MkdirAll(viewDir, 0755); err != nil {
		return fmt.Errorf("failed to create internal/view dir: %w", err)
	}
	layoutTmpl, err := readTemplateContent(router, "web_layout")
	if err != nil {
		return err
	}
	if err := writeTemplate(filepath.Join(viewDir, "layout.templ"), layoutTmpl, projConfig); err != nil {
		return err
	}

	return nil
}

// runTemplGenerate shells out to the templ codegen tool so freshly scaffolded
// .templ files have a matching _templ.go immediately, mirroring the existing
// `go mod tidy` exec.Command pattern used elsewhere in justgo.
func runTemplGenerate(projectDir string) {
	fmt.Println("Running templ generate...")
	cmdTempl := exec.Command("go", "run", "github.com/a-h/templ/cmd/templ@latest", "generate")
	cmdTempl.Dir = projectDir
	if out, err := cmdTempl.CombinedOutput(); err != nil {
		fmt.Printf("Warning: templ generate failed: %s\n", string(out))
	}
}

func generateProject(projectName, goVersion, router string, useDB bool, dbEngine string, useObs bool, architecture, messageBroker, brokerBackend string, useWeb, useConfigSource, useESB bool, dependencies []string) error {
	projectDir := filepath.Join(".", projectName)
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		return fmt.Errorf("failed to create root dir: %w", err)
	}

	isHexagonal := architecture == "hexagonal"

	// Save config
	cfg := JustGoConfig{
		ProjectName:     projectName,
		Router:          router,
		UseDB:           useDB,
		DBEngine:        dbEngine,
		UseObs:          useObs,
		Architecture:    architecture,
		MessageBroker:   messageBroker,
		BrokerBackend:   brokerBackend,
		UseWeb:          useWeb,
		UseConfigSource: useConfigSource,
		UseESB:          useESB,
	}
	cfgBytes, err := json.MarshalIndent(cfg, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(projectDir, ".justgo.json"), cfgBytes, 0644)
	}

	projConfig := ProjectConfig{
		ProjectName:     projectName,
		ModulePath:      projectName,
		Router:          router,
		UseDB:           useDB,
		DBEngine:        dbEngine,
		UseObs:          useObs,
		Architecture:    architecture,
		MessageBroker:   messageBroker,
		BrokerBackend:   brokerBackend,
		UseWeb:          useWeb,
		UseConfigSource: useConfigSource,
		UseESB:          useESB,
	}

	// Create internal/config/ config.go file and .env file
	configDir := filepath.Join(projectDir, "internal", "config")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return fmt.Errorf("failed to create config dir: %w", err)
	}
	configTmpl, err := readTemplateContent(router, "config")
	if err != nil {
		return err
	}
	if err := writeTemplate(filepath.Join(configDir, "config.go"), configTmpl, projConfig); err != nil {
		return err
	}
	envTmpl, err := readTemplateContent(router, "env")
	if err != nil {
		return err
	}
	if err := writeTemplate(filepath.Join(projectDir, ".env"), envTmpl, projConfig); err != nil {
		return err
	}

	// Create database & sqlc files if useDB is enabled
	if useDB {
		dbDir := filepath.Join(projectDir, "pkg", "database")
		if err := os.MkdirAll(dbDir, 0755); err != nil {
			return fmt.Errorf("failed to create db dir: %w", err)
		}
		dbTmpl, err := readTemplateContent(router, "database")
		if err == nil {
			if err := writeTemplate(filepath.Join(dbDir, "db.go"), dbTmpl, projConfig); err != nil {
				return err
			}
		}

		// Create db/migrations/ directory (shared across both architectures)
		dbMigrationsDir := filepath.Join(projectDir, "db", "migrations")
		if err := os.MkdirAll(dbMigrationsDir, 0755); err != nil {
			return fmt.Errorf("failed to create db migrations dir: %w", err)
		}
		// Create a placeholder .gitkeep in migrations
		_ = os.WriteFile(filepath.Join(dbMigrationsDir, ".gitkeep"), []byte(""), 0644)

		if isHexagonal {
			// Hexagonal: each module owns its own schema/queries under
			// db/modules/<name>/, wired into sqlc.yaml as they're generated
			// via `justgo gen module`. Start with an empty `sql:` list.
			hexSqlcTmpl, err := readTemplateContent(router, "hex_sqlc")
			if err == nil {
				if err := writeTemplate(filepath.Join(projectDir, "sqlc.yaml"), hexSqlcTmpl, projConfig); err != nil {
					return err
				}
			}
		} else {
			dbSchemaDir := filepath.Join(projectDir, "db")
			dbQueriesDir := filepath.Join(projectDir, "db", "queries")
			if err := os.MkdirAll(dbQueriesDir, 0755); err != nil {
				return fmt.Errorf("failed to create db queries dir: %w", err)
			}

			sqlcTmpl, err := readTemplateContent(router, "sqlc")
			if err == nil {
				if err := writeTemplate(filepath.Join(projectDir, "sqlc.yaml"), sqlcTmpl, projConfig); err != nil {
					return err
				}
			}
			schemaTmpl, err := readTemplateContent(router, "schema")
			if err == nil {
				if err := writeTemplate(filepath.Join(dbSchemaDir, "schema.sql"), schemaTmpl, projConfig); err != nil {
					return err
				}
			}
			queryTmpl, err := readTemplateContent(router, "query")
			if err == nil {
				if err := writeTemplate(filepath.Join(dbQueriesDir, "query.sql"), queryTmpl, projConfig); err != nil {
					return err
				}
			}
		}
	}

	// Create Dockerfile and docker-compose.yml files
	dockerfileTmpl, err := readTemplateContent(router, "dockerfile")
	if err == nil {
		if err := writeTemplate(filepath.Join(projectDir, "Dockerfile"), dockerfileTmpl, projConfig); err != nil {
			return err
		}
	}
	dockerComposeTmpl, err := readTemplateContent(router, "docker_compose")
	if err == nil {
		if err := writeTemplate(filepath.Join(projectDir, "docker-compose.yml"), dockerComposeTmpl, projConfig); err != nil {
			return err
		}
	}

	// Scaffold the cross-module message bus for hexagonal projects.
	if isHexagonal && messageBroker != "" && messageBroker != "direct" {
		busDir := filepath.Join(projectDir, "pkg", "bus")
		if err := os.MkdirAll(busDir, 0755); err != nil {
			return fmt.Errorf("failed to create bus dir: %w", err)
		}

		busTmplName := "bus_inmemory"
		if messageBroker == "watermill" {
			busTmplName = "bus_watermill_common"
		}
		busTmpl, err := readTemplateContent(router, busTmplName)
		if err != nil {
			return err
		}
		if err := writeTemplate(filepath.Join(busDir, "bus.go"), busTmpl, projConfig); err != nil {
			return err
		}

		if messageBroker == "watermill" {
			backendTmplName := "bus_watermill_rabbitmq"
			if brokerBackend == "kafka" {
				backendTmplName = "bus_watermill_kafka"
			}
			backendTmpl, err := readTemplateContent(router, backendTmplName)
			if err != nil {
				return err
			}
			if err := writeTemplate(filepath.Join(busDir, "watermill_bus.go"), backendTmpl, projConfig); err != nil {
				return err
			}
		}
	}

	// Scaffold the Server-Rendered UI plumbing (Standard Clean Architecture
	// only, enforced by the UseWeb prompt during runNewProjectFlow).
	if useWeb {
		if err := scaffoldWebUI(projectDir, router, projConfig); err != nil {
			return err
		}
	}

	// Scaffold the generic config-file data source helper (e.g. for a JSON
	// file mounted from a Kubernetes ConfigMap, read once at startup).
	// Composable with useDB — a service can have both.
	if useConfigSource {
		csDir := filepath.Join(projectDir, "pkg", "configsource")
		if err := os.MkdirAll(csDir, 0755); err != nil {
			return fmt.Errorf("failed to create configsource dir: %w", err)
		}
		csTmpl, err := readTemplateContent(router, "configsource")
		if err == nil {
			if err := writeTemplate(filepath.Join(csDir, "config_source.go"), csTmpl, projConfig); err != nil {
				return err
			}
		}
	}

	structureText := defaultStructure
	if isHexagonal {
		structureText = defaultStructureHexagonal
	}
	// Overridable top-level skeleton: an override pack's local
	// templates/structure.txt (or templates/structure_hexagonal.txt) takes
	// priority over justgo's embedded defaults, same local-then-embedded
	// resolution order as everything else — lets an override pack pre-create
	// its own top-level dirs (e.g. internal/shared/, internal/server/, _mock/)
	// before any domain exists.
	overrideStructureName := "structure.txt"
	if isHexagonal {
		overrideStructureName = "structure_hexagonal.txt"
	}
	if localStructure, err := os.ReadFile(filepath.Join("templates", overrideStructureName)); err == nil {
		structureText = string(localStructure)
	}
	lines := strings.Split(structureText, "\n")

	stack := make([]string, 20)
	stack[0] = projectDir

	createdDirs := make(map[string]bool)

	for _, line := range lines {
		name, isDir, level, valid := parseLine(line)
		if !valid {
			continue
		}

		if level == 0 {
			continue
		}

		mappedName, ok := mapName(name, projectName)
		if !ok {
			continue
		}

		parentPath := stack[level-1]
		fullPath := filepath.Join(parentPath, mappedName)

		if isDir {
			stack[level] = fullPath
			if err := os.MkdirAll(fullPath, 0755); err != nil {
				return fmt.Errorf("failed to create directory %s: %w", fullPath, err)
			}
			createdDirs[fullPath] = true
			
			if strings.HasSuffix(filepath.ToSlash(fullPath), "cmd/"+projectName) {
				mainGoPath := filepath.Join(fullPath, "main.go")
				mainTmplName := "main.go"
				if isHexagonal {
					mainTmplName = "hex_main.go"
				}
				tmpl, err := readTemplateContent(router, mainTmplName)
				if err != nil {
					return err
				}
				if err := writeTemplate(mainGoPath, tmpl, projConfig); err != nil {
					return err
				}
			}
		} else {
			if mappedName == "go.mod" {
				continue
			}
			
			tmpl, err := readTemplateContent(router, mappedName)
			if err == nil {
				if err := writeTemplate(fullPath, tmpl, projConfig); err != nil {
					return err
				}
			} else {
				f, err := os.Create(fullPath)
				if err != nil {
					return fmt.Errorf("failed to create file %s: %w", fullPath, err)
				}
				f.Close()
			}
		}
	}

	for dirPath := range createdDirs {
		cleanPath := filepath.Clean(dirPath)
		relPath, err := filepath.Rel(projectDir, cleanPath)
		if err != nil {
			continue
		}
		
		parts := strings.Split(filepath.ToSlash(relPath), "/")
		isGoPackageDir := false
		var pkgName string
		
		if len(parts) == 3 && parts[0] == "internal" && parts[1] == projectName {
			isGoPackageDir = true
			pkgName = parts[2]
		} else if len(parts) == 2 && parts[0] == "pkg" {
			isGoPackageDir = true
			pkgName = parts[1]
		}
		
		if isGoPackageDir && pkgName != "" {
			goFilePath := filepath.Join(cleanPath, pkgName+".go")
			content := fmt.Sprintf("package %s\n", pkgName)
			if err := os.WriteFile(goFilePath, []byte(content), 0644); err != nil {
				return fmt.Errorf("failed to create package file in %s: %w", cleanPath, err)
			}
		} else {
			entries, err := os.ReadDir(cleanPath)
			if err == nil && len(entries) == 0 {
				gitKeepPath := filepath.Join(cleanPath, ".gitkeep")
				_ = os.WriteFile(gitKeepPath, []byte(""), 0644)
			}
		}
	}

	fmt.Println("Initializing Go module...")
	cmdInit := exec.Command("go", "mod", "init", projectName)
	cmdInit.Dir = projectDir
	if out, err := cmdInit.CombinedOutput(); err != nil {
		return fmt.Errorf("go mod init failed: %s: %w", string(out), err)
	}

	cmdVer := exec.Command("go", "mod", "edit", "-go="+goVersion)
	cmdVer.Dir = projectDir
	_ = cmdVer.Run()

	if len(dependencies) > 0 {
		fmt.Println("Installing dependencies...")
		for _, dep := range dependencies {
			fmt.Printf("  go get %s...\n", dep)
			cmdGet := exec.Command("go", "get", dep)
			cmdGet.Dir = projectDir
			if out, err := cmdGet.CombinedOutput(); err != nil {
				fmt.Printf("Warning: failed to get %s: %s\n", dep, string(out))
			}
		}
	}

	if useWeb {
		// templ generate must run before `go mod tidy` below: it produces
		// the _templ.go files that actually import github.com/a-h/templ,
		// otherwise tidy sees an unused require (nothing imports it yet)
		// and strips it right back out.
		runTemplGenerate(projectDir)
	}

	fmt.Println("Tidying up Go module...")
	cmdTidy := exec.Command("go", "mod", "tidy")
	cmdTidy.Dir = projectDir
	_ = cmdTidy.Run()

	return nil
}

func detectProjectRoot() (root string, modulePath string, projectName string, err error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", "", "", err
	}

	for {
		goModPath := filepath.Join(dir, "go.mod")
		if _, err := os.Stat(goModPath); err == nil {
			content, err := os.ReadFile(goModPath)
			if err != nil {
				return "", "", "", fmt.Errorf("failed to read go.mod: %w", err)
			}
			
			lines := strings.Split(string(content), "\n")
			for _, line := range lines {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "module ") {
					modulePath = strings.TrimSpace(strings.TrimPrefix(trimmed, "module "))
					projectName = filepath.Base(modulePath)
					return dir, modulePath, projectName, nil
				}
			}
			return dir, "", filepath.Base(dir), nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	return "", "", "", fmt.Errorf("go.mod not found in this directory or any parent directories")
}

func injectCodegenMarkers(projectRoot, projectName, modulePath, domainName, router string) error {
	var routerVar string
	switch router {
	case "gin":
		routerVar = "r"
	case "fiber":
		routerVar = "app"
	default:
		routerVar = "mux"
	}

	useDB := false
	if cfg, err := loadProjectConfig(projectRoot); err == nil {
		useDB = cfg.UseDB
	}

	importLines := []string{
		fmt.Sprintf("\t%s \"%s/internal/%s\"", domainName, modulePath, domainName),
	}

	var initArgs string
	if useDB {
		initArgs = "db"
	}

	wireLines := []string{
		fmt.Sprintf("\t// Wire up %s domain", domainName),
		fmt.Sprintf("\t%s.Init(%s).RegisterRoutes(%s)", domainName, initArgs, routerVar),
	}

	return injectMarkers(projectRoot, importLines, wireLines)
}

// injectHexModuleMarkers wires a hexagonal module into cmd/<project>/main.go,
// analogous to injectCodegenMarkers but pointing at modules/<name> and
// calling <name>.New(...).RegisterRoutes(...) instead of .Init(...).
func injectHexModuleMarkers(projectRoot, projectName, modulePath, moduleName, router string, useDB bool, messageBroker string) error {
	var routerVar string
	switch router {
	case "gin":
		routerVar = "r"
	case "fiber":
		routerVar = "app"
	default:
		routerVar = "mux"
	}

	importLines := []string{
		fmt.Sprintf("\t%s \"%s/modules/%s/module\"", moduleName, modulePath, moduleName),
	}

	var callArgs []string
	if useDB {
		callArgs = append(callArgs, "db")
	}
	if messageBroker != "direct" {
		callArgs = append(callArgs, "msgBus")
	}

	wireLines := []string{
		fmt.Sprintf("\t// Wire up %s module", moduleName),
		fmt.Sprintf("\t%s.New(%s).RegisterRoutes(%s)", moduleName, strings.Join(callArgs, ", "), routerVar),
	}

	return injectMarkers(projectRoot, importLines, wireLines)
}

// injectMarkers walks projectRoot's .go files looking for the
// `// [justgo:imports]` / `// [justgo:wire]` comment markers and splices
// importLines/wireLines directly after each, shared by both the standard
// (injectCodegenMarkers) and hexagonal (injectHexModuleMarkers) wiring paths.
func injectMarkers(projectRoot string, importLines, wireLines []string) error {
	return filepath.Walk(projectRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			name := info.Name()
			if name == ".git" || name == "vendor" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}

		if filepath.Ext(path) != ".go" {
			return nil
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		strContent := string(content)
		if !strings.Contains(strContent, "// [justgo:imports]") && !strings.Contains(strContent, "// [justgo:wire]") {
			return nil
		}

		lines := strings.Split(strContent, "\n")
		var newLines []string
		modified := false

		for _, line := range lines {
			if strings.Contains(line, "// [justgo:imports]") {
				newLines = append(newLines, line)
				for _, imp := range importLines {
					newLines = append(newLines, imp)
				}
				modified = true
			} else if strings.Contains(line, "// [justgo:wire]") {
				newLines = append(newLines, line)
				for _, w := range wireLines {
					newLines = append(newLines, w)
				}
				modified = true
			} else {
				newLines = append(newLines, line)
			}
		}

		if modified {
			output := strings.Join(newLines, "\n")
			err = os.WriteFile(path, []byte(output), 0644)
			if err != nil {
				return fmt.Errorf("failed to write modified file %s: %w", path, err)
			}
			fmt.Printf("Injected wire-up code into %s\n", filepath.Base(path))
		}

		return nil
	})
}

func parseLine(line string) (name string, isDir bool, level int, valid bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", false, 0, false
	}
	
	cleanLine := strings.Map(func(r rune) rune {
		if r == '│' || r == '├' || r == '└' || r == '─' || r == '|' || r == ' ' {
			return -1
		}
		return r
	}, line)
	
	if cleanLine == "" || strings.HasPrefix(cleanLine, "#") || cleanLine == "..." {
		return "", false, 0, false
	}

	if trimmed == "." {
		return ".", true, 0, true
	}

	runes := []rune(line)
	connIndex := -1
	for i, r := range runes {
		if r == '├' || r == '└' || r == '+' {
			connIndex = i
			break
		}
	}

	if connIndex == -1 {
		return "", false, 0, false
	}

	level = connIndex/4 + 1

	if connIndex+4 >= len(runes) {
		return "", false, 0, false
	}
	nameRunes := runes[connIndex+4:]
	name = strings.TrimSpace(string(nameRunes))
	
	if strings.HasSuffix(name, "/") {
		isDir = true
		name = strings.TrimSuffix(name, "/")
	}

	return name, isDir, level, true
}

func mapName(name string, projectName string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "..." {
		return "", false
	}
	
	if strings.HasPrefix(name, "your_app_1") {
		return strings.Replace(name, "your_app_1", projectName, 1), true
	}
	if strings.HasPrefix(name, "your_app_2") || strings.HasPrefix(name, "your_app_3") {
		return "", false
	}
	
	if strings.HasPrefix(name, "your_app_domain_1") {
		return strings.Replace(name, "your_app_domain_1", projectName, 1), true
	}
	if strings.HasPrefix(name, "your_app_domain_2") {
		return "", false
	}
	
	if strings.HasPrefix(name, "your_public_lib_1") {
		return strings.Replace(name, "your_public_lib_1", "utils", 1), true
	}
	if strings.HasPrefix(name, "your_public_lib_2") || strings.HasPrefix(name, "your_public_lib_3") {
		return "", false
	}
	
	return name, true
}

func writeTemplate(path, tmplContent string, config any) error {
	t, err := template.New("tmpl").Parse(tmplContent)
	if err != nil {
		return fmt.Errorf("failed to parse template: %w", err)
	}

	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("failed to create file %s: %w", path, err)
	}
	defer f.Close()

	if err := t.Execute(f, config); err != nil {
		return fmt.Errorf("failed to execute template on %s: %w", path, err)
	}

	return nil
}

func toCamelCase(s string) string {
	if s == "" {
		return ""
	}
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '-' || r == '_'
	})
	for i, part := range parts {
		if len(part) > 0 {
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, "")
}

func runGranularGenFlow(layer string, domainName string, extraArgs []string) {
	layer = strings.ToLower(strings.TrimSpace(layer))
	domainName = strings.ToLower(strings.TrimSpace(domainName))
	if domainName == "" {
		fmt.Println("Error: invalid domain name")
		return
	}

	root, modulePath, projectName, err := detectProjectRoot()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}

	router := "gin"
	useDB := false
	useConfigSource := false
	useESB := false
	architecture := "standard"
	if cfg, err := loadProjectConfig(root); err == nil {
		router = cfg.Router
		useDB = cfg.UseDB
		useConfigSource = cfg.UseConfigSource
		useESB = cfg.UseESB
		if cfg.Architecture != "" {
			architecture = cfg.Architecture
		}
	}

	// An override pack's templates/domain_spec.json takes priority over the
	// built-in Standard/Hexagonal choice entirely — see loadDomainSpec.
	spec, err := loadDomainSpec()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	if spec != nil {
		runGranularDomainSpecFlow(spec, root, modulePath, projectName, router, domainName, layer, useDB, useConfigSource, useESB)
		return
	}

	if layer == "view" {
		runGenViewFlow(root, modulePath, projectName, router, domainName, extraArgs)
		return
	}

	if architecture == "hexagonal" {
		fmt.Println("Error: this project uses Modular Monolith (Hexagonal) architecture, not Standard Clean Architecture.")
		fmt.Printf("Use 'justgo gen module %s %s' instead.\n", domainName, layer)
		return
	}

	domainCamel := toCamelCase(domainName)
	domainLower := strings.ToLower(domainName)

	dcfg := DomainConfig{
		ProjectName: projectName,
		ModulePath:  modulePath,
		DomainName:  domainName,
		DomainCamel: domainCamel,
		DomainLower: domainLower,
		UseDB:       useDB,
	}

	// Define specific target files
	files := map[string]string{
		"model":      fmt.Sprintf("internal/%s/model/%s_model.go", domainLower, domainLower),
		"repository": fmt.Sprintf("internal/%s/repository/%s_repository.go", domainLower, domainLower),
		"usecase":    fmt.Sprintf("internal/%s/usecase/%s_usecase.go", domainLower, domainLower),
		"handler":    fmt.Sprintf("internal/%s/handler/%s_handler.go", domainLower, domainLower),
		"init":       fmt.Sprintf("internal/%s/init.go", domainLower),
		"routes":     fmt.Sprintf("internal/%s/routes.go", domainLower),
	}

	targetFilePath, exists := files[layer]
	if !exists {
		fmt.Printf("Error: unknown layer '%s'. Supported layers: model, repository, usecase, handler, init, routes\n", layer)
		return
	}

	// 1. If we are generating/updating a handler with an endpoint action:
	if layer == "handler" && len(extraArgs) > 0 {
		actionName := extraArgs[0]
		if strings.HasPrefix(actionName, "-") {
			fmt.Println("Error: please specify an endpoint action name. Example: justgo gen handler billing Create")
			return
		}
		appendHandlerEndpoint(root, router, projectName, modulePath, domainLower, domainCamel, actionName, extraArgs[1:])
		return
	}

	// 2. Otherwise, generate only the single specific layer file:
	dir := filepath.Dir(targetFilePath)
	if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
		fmt.Printf("Error creating dir %s: %v\n", dir, err)
		return
	}

	tmpl, err := readTemplateContent(router, layer)
	if err != nil {
		fmt.Printf("Error reading template %s: %v\n", layer, err)
		return
	}

	fullPath := filepath.Join(root, targetFilePath)
	f, err := os.Create(fullPath)
	if err != nil {
		fmt.Printf("Error creating file %s: %v\n", targetFilePath, err)
		return
	}
	defer f.Close()

	t, err := template.New("tmpl").Parse(tmpl)
	if err == nil {
		_ = t.Execute(f, dcfg)
	}

	fmt.Printf("Generated specific layer '%s' at: %s\n", layer, targetFilePath)

	if layer == "repository" || layer == "usecase" {
		runMockgen(root, modulePath, domainLower, domainCamel)
	}

	// Inject wiring in main.go if we generated routes or init
	if layer == "routes" || layer == "init" {
		fmt.Println("Wiring up routes and imports in main.go...")
		_ = injectCodegenMarkers(root, projectName, modulePath, domainName, router)
	}
}

func appendHandlerEndpoint(root, router, projectName, modulePath, domainLower, domainCamel, actionName string, args []string) {
	// Parse method and path
	method := "GET"
	actionLower := strings.ToLower(actionName)
	actionCamel := toCamelCase(actionName)
	path := "/" + domainLower + "/" + actionLower

	for _, arg := range args {
		if strings.HasPrefix(arg, "--method=") {
			method = strings.ToUpper(strings.TrimPrefix(arg, "--method="))
		} else if strings.HasPrefix(arg, "--path=") {
			path = strings.TrimPrefix(arg, "--path=")
		}
	}

	handlerFile := filepath.Join(root, "internal", domainLower, "handler", domainLower+"_handler.go")
	routesFile := filepath.Join(root, "internal", domainLower, "routes.go")

	dcfg := DomainConfig{
		ProjectName: projectName,
		ModulePath:  modulePath,
		DomainName:  domainLower,
		DomainCamel: domainCamel,
		DomainLower: domainLower,
	}

	// 1. Generate base files first if they do not exist
	if _, err := os.Stat(handlerFile); os.IsNotExist(err) {
		fmt.Printf("Handler file not found. Scaffolding base handler first...\n")
		_ = os.MkdirAll(filepath.Dir(handlerFile), 0755)
		tmpl, _ := readTemplateContent(router, "handler")
		f, _ := os.Create(handlerFile)
		t, _ := template.New("tmpl").Parse(tmpl)
		_ = t.Execute(f, dcfg)
		f.Close()
	}
	if _, err := os.Stat(routesFile); os.IsNotExist(err) {
		fmt.Printf("Routes file not found. Scaffolding base routes first...\n")
		_ = os.MkdirAll(filepath.Dir(routesFile), 0755)
		tmpl, _ := readTemplateContent(router, "routes")
		f, _ := os.Create(routesFile)
		t, _ := template.New("tmpl").Parse(tmpl)
		_ = t.Execute(f, dcfg)
		f.Close()
	}

	// 2. Append new handler method to the handler file
	handlerContent, err := os.ReadFile(handlerFile)
	if err != nil {
		fmt.Printf("Error reading handler file: %v\n", err)
		return
	}

	var methodBlock string
	switch router {
	case "gin":
		methodBlock = fmt.Sprintf("\nfunc (h *%sHandler) %s(c *gin.Context) {\n\tctx := c.Request.Context()\n\t// TODO: implement endpoint business logic\n\tc.JSON(http.StatusOK, gin.H{\"message\": \"implemented %s\"})\n}\n", domainCamel, actionCamel, actionCamel)
	case "fiber":
		methodBlock = fmt.Sprintf("\nfunc (h *%sHandler) %s(c fiber.Ctx) error {\n\tctx := c.Context()\n\t// TODO: implement endpoint business logic\n\treturn c.JSON(fiber.Map{\"message\": \"implemented %s\"})\n}\n", domainCamel, actionCamel, actionCamel)
	default: // std
		methodBlock = fmt.Sprintf("\nfunc (h *%sHandler) %s(w http.ResponseWriter, r *http.Request) {\n\tctx := r.Context()\n\t// TODO: implement endpoint business logic\n\tw.Header().Set(\"Content-Type\", \"application/json\")\n\tw.Write([]byte(`{\"message\": \"implemented %s\"}`))\n}\n", domainCamel, actionCamel, actionCamel)
	}

	newHandlerContent := string(handlerContent) + methodBlock
	if err := os.WriteFile(handlerFile, []byte(newHandlerContent), 0644); err != nil {
		fmt.Printf("Error writing handler endpoint method: %v\n", err)
		return
	}
	fmt.Printf("Appended method %s to: %s\n", actionCamel, handlerFile)

	// 3. Register route in routes.go using comment marker
	routesContent, err := os.ReadFile(routesFile)
	if err != nil {
		fmt.Printf("Error reading routes file: %v\n", err)
		return
	}

	var routeLine string
	switch router {
	case "gin":
		methodCall := strings.ToUpper(method)
		routeLine = fmt.Sprintf("\tr.%s(\"%s\", d.Handler.%s)\n\t// [justgo:routes]", methodCall, path, actionCamel)
	case "fiber":
		var methodCall string
		switch strings.ToUpper(method) {
		case "POST":
			methodCall = "Post"
		case "PUT":
			methodCall = "Put"
		case "DELETE":
			methodCall = "Delete"
		default:
			methodCall = "Get"
		}
		routeLine = fmt.Sprintf("\tapp.%s(\"%s\", d.Handler.%s)\n\t// [justgo:routes]", methodCall, path, actionCamel)
	default: // std
		methodCall := strings.ToUpper(method)
		routeLine = fmt.Sprintf("\tmux.HandleFunc(\"%s %s\", d.Handler.%s)\n\t// [justgo:routes]", methodCall, path, actionCamel)
	}

	routesStr := string(routesContent)
	if strings.Contains(routesStr, "// [justgo:routes]") {
		routesStr = strings.Replace(routesStr, "// [justgo:routes]", routeLine, 1)
	} else {
		lastBrace := strings.LastIndex(routesStr, "}")
		if lastBrace != -1 {
			routesStr = routesStr[:lastBrace] + routeLine + "\n" + routesStr[lastBrace:]
		}
	}

	if err := os.WriteFile(routesFile, []byte(routesStr), 0644); err != nil {
		fmt.Printf("Error writing route registration: %v\n", err)
		return
	}
	fmt.Printf("Registered route %s %s in: %s\n", method, path, routesFile)
}

// runGenViewFlow dispatches `justgo gen view <name> [--from=a,b,c]` to either
// the single-domain attach flow (justgo gen view <domain>) or, when --from=
// is present, the multi-domain composite flow.
func runGenViewFlow(root, modulePath, projectName, router, name string, extraArgs []string) {
	var fromDomains []string
	for _, arg := range extraArgs {
		if strings.HasPrefix(arg, "--from=") {
			raw := strings.TrimPrefix(arg, "--from=")
			for _, d := range strings.Split(raw, ",") {
				d = strings.ToLower(strings.TrimSpace(d))
				if d != "" {
					fromDomains = append(fromDomains, d)
				}
			}
		}
	}

	cfg, err := loadProjectConfig(root)
	if err != nil {
		fmt.Printf("Error: could not read .justgo.json: %v\n", err)
		return
	}
	if cfg.Architecture == "hexagonal" {
		fmt.Println("Error: 'gen view' is only supported for Standard Clean Architecture projects (v1).")
		return
	}

	if len(fromDomains) > 0 {
		runGenCompositeViewFlow(root, modulePath, projectName, router, name, fromDomains, cfg)
		return
	}

	runGenSingleViewFlow(root, modulePath, projectName, router, name, cfg)
}

// ensureWebUIScaffolded lazily bootstraps internal/webassets/ and
// internal/view/layout.templ and flips UseWeb=true in .justgo.json when a
// project was created with UseWeb=false (or predates this feature) — so
// `gen view` never requires re-running `justgo new`.
func ensureWebUIScaffolded(root, router, projectName string, cfg *JustGoConfig) error {
	layoutPath := filepath.Join(root, "internal", "view", "layout.templ")
	if _, err := os.Stat(layoutPath); err == nil {
		return nil
	}

	fmt.Println("Web UI plumbing not found. Bootstrapping internal/webassets and internal/view...")
	projConfig := ProjectConfig{
		ProjectName:   projectName,
		ModulePath:    projectName,
		Router:        cfg.Router,
		UseDB:         cfg.UseDB,
		DBEngine:      cfg.DBEngine,
		UseObs:        cfg.UseObs,
		Architecture:  cfg.Architecture,
		MessageBroker: cfg.MessageBroker,
		BrokerBackend: cfg.BrokerBackend,
		UseWeb:        true,
	}
	if err := scaffoldWebUI(root, router, projConfig); err != nil {
		return err
	}

	if !cfg.UseWeb {
		cfg.UseWeb = true
		if cfgBytes, err := json.MarshalIndent(cfg, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(root, ".justgo.json"), cfgBytes, 0644)
		}

		fmt.Println("Installing github.com/a-h/templ...")
		cmdGet := exec.Command("go", "get", "github.com/a-h/templ")
		cmdGet.Dir = root
		if out, err := cmdGet.CombinedOutput(); err != nil {
			fmt.Printf("Warning: failed to get github.com/a-h/templ: %s\n", string(out))
		}
	}

	return nil
}

// injectGoImport splices importLine (a full quoted import path, e.g.
// `"module/internal/billing/view"`) into an existing file's `import (`
// block, right after the opening paren. No-ops if the import is already
// present, so callers can safely re-run it.
func injectGoImport(filePath, importLine string) error {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}
	str := string(content)
	if strings.Contains(str, strings.TrimSpace(importLine)) {
		return nil
	}
	idx := strings.Index(str, "import (")
	if idx == -1 {
		return fmt.Errorf("no import block found in %s", filePath)
	}
	insertAt := idx + len("import (")
	updated := str[:insertAt] + "\n" + importLine + str[insertAt:]
	return os.WriteFile(filePath, []byte(updated), 0644)
}

// appendViewHandlerMethod injects the domain's view package import (if not
// already present) and appends a View<DomainCamel> method to an existing
// generated handler file, rendering the domain's templ view instead of JSON.
// Idempotent: does nothing if the method already exists.
func appendViewHandlerMethod(handlerFile, router, modulePath, domainLower, domainCamel string) error {
	content, err := os.ReadFile(handlerFile)
	if err != nil {
		return err
	}
	marker := fmt.Sprintf("View%s(", domainCamel)
	if strings.Contains(string(content), marker) {
		return nil
	}

	viewImport := fmt.Sprintf("\t\"%s/internal/%s/view\"", modulePath, domainLower)
	if err := injectGoImport(handlerFile, viewImport); err != nil {
		return err
	}

	// Re-read: injectGoImport may have just modified the file on disk.
	content, err = os.ReadFile(handlerFile)
	if err != nil {
		return err
	}

	var methodBlock string
	switch router {
	case "gin":
		methodBlock = fmt.Sprintf(`
func (h *%sHandler) View%s(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.Query("id")
	if id == "" {
		id = "default"
	}
	res, err := h.usecase.GetByID(ctx, id)
	if err != nil {
		c.String(http.StatusInternalServerError, err.Error())
		return
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	_ = view.%sView(res).Render(ctx, c.Writer)
}
`, domainCamel, domainCamel, domainCamel)
	case "fiber":
		methodBlock = fmt.Sprintf(`
func (h *%sHandler) View%s(c fiber.Ctx) error {
	ctx := c.Context()
	id := c.Query("id")
	if id == "" {
		id = "default"
	}
	res, err := h.usecase.GetByID(ctx, id)
	if err != nil {
		return c.Status(http.StatusInternalServerError).SendString(err.Error())
	}
	c.Set("Content-Type", "text/html; charset=utf-8")
	return view.%sView(res).Render(ctx, c.Response().BodyWriter())
}
`, domainCamel, domainCamel, domainCamel)
	default: // std
		methodBlock = fmt.Sprintf(`
func (h *%sHandler) View%s(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.URL.Query().Get("id")
	if id == "" {
		id = "default"
	}
	res, err := h.usecase.GetByID(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = view.%sView(res).Render(ctx, w)
}
`, domainCamel, domainCamel, domainCamel)
	}

	return os.WriteFile(handlerFile, append(content, []byte(methodBlock)...), 0644)
}

// appendViewRoute registers "GET /<domain>/view" -> d.Handler.View<DomainCamel>
// via the existing "// [justgo:routes]" marker, the same append mechanism
// appendHandlerEndpoint uses for ad hoc actions. Idempotent.
func appendViewRoute(routesFile, router, domainLower, domainCamel string) error {
	content, err := os.ReadFile(routesFile)
	if err != nil {
		return err
	}
	str := string(content)

	handlerCall := fmt.Sprintf("d.Handler.View%s", domainCamel)
	if strings.Contains(str, handlerCall) {
		return nil
	}

	path := "/" + domainLower + "/view"
	var routeLine string
	switch router {
	case "gin":
		routeLine = fmt.Sprintf("\tr.GET(\"%s\", %s)\n\t// [justgo:routes]", path, handlerCall)
	case "fiber":
		routeLine = fmt.Sprintf("\tapp.Get(\"%s\", %s)\n\t// [justgo:routes]", path, handlerCall)
	default: // std
		routeLine = fmt.Sprintf("\tmux.HandleFunc(\"GET %s\", %s)\n\t// [justgo:routes]", path, handlerCall)
	}

	if strings.Contains(str, "// [justgo:routes]") {
		str = strings.Replace(str, "// [justgo:routes]", routeLine, 1)
	} else {
		lastBrace := strings.LastIndex(str, "}")
		if lastBrace != -1 {
			str = str[:lastBrace] + routeLine + "\n" + str[lastBrace:]
		}
	}

	return os.WriteFile(routesFile, []byte(str), 0644)
}

// runGenSingleViewFlow implements `justgo gen view <domain>`: attaches a new
// GET /<domain>/view HTML endpoint onto an already-generated domain, leaving
// its existing JSON API untouched.
func runGenSingleViewFlow(root, modulePath, projectName, router, domainName string, cfg *JustGoConfig) {
	domainLower := strings.ToLower(strings.TrimSpace(domainName))
	domainCamel := toCamelCase(domainLower)

	handlerFile := filepath.Join(root, "internal", domainLower, "handler", domainLower+"_handler.go")
	if _, err := os.Stat(handlerFile); os.IsNotExist(err) {
		fmt.Printf("Error: domain '%s' has not been generated yet. Run 'justgo gen %s' first.\n", domainLower, domainLower)
		return
	}

	if err := ensureWebUIScaffolded(root, router, projectName, cfg); err != nil {
		fmt.Printf("Error bootstrapping web UI: %v\n", err)
		return
	}

	dcfg := DomainConfig{
		ProjectName: projectName,
		ModulePath:  modulePath,
		DomainName:  domainLower,
		DomainCamel: domainCamel,
		DomainLower: domainLower,
		UseDB:       cfg.UseDB,
		UseWeb:      true,
	}

	viewDir := filepath.Join(root, "internal", domainLower, "view")
	if err := os.MkdirAll(viewDir, 0755); err != nil {
		fmt.Printf("Error creating view dir: %v\n", err)
		return
	}
	viewTmpl, err := readTemplateContent(router, "view")
	if err != nil {
		fmt.Printf("Error loading view template: %v\n", err)
		return
	}
	viewFile := filepath.Join(viewDir, domainLower+"_view.templ")
	if err := writeTemplate(viewFile, viewTmpl, dcfg); err != nil {
		fmt.Printf("Error writing view file: %v\n", err)
		return
	}
	fmt.Printf("Created: %s\n", filepath.Join("internal", domainLower, "view", domainLower+"_view.templ"))

	if err := appendViewHandlerMethod(handlerFile, router, modulePath, domainLower, domainCamel); err != nil {
		fmt.Printf("Error appending view handler method: %v\n", err)
		return
	}
	fmt.Printf("Appended method View%s to: %s\n", domainCamel, handlerFile)

	routesFile := filepath.Join(root, "internal", domainLower, "routes.go")
	if err := appendViewRoute(routesFile, router, domainLower, domainCamel); err != nil {
		fmt.Printf("Error registering view route: %v\n", err)
		return
	}
	fmt.Printf("Registered route GET /%s/view in: %s\n", domainLower, routesFile)

	runTemplGenerate(root)

	fmt.Println("Done! View generated and wired up successfully.")
}

// rewireDomainToVariable rewrites an existing throwaway inline wiring line
// in cmd/<project>/main.go (as generated by injectCodegenMarkers:
// "<domain>.Init(<args>).RegisterRoutes(<routerVar>)") into a two-step form
// that binds a "<domain>Domain" variable, so a composite view can later
// reference that domain's already-wired Usecase. Idempotent: if the
// two-step form is already present (e.g. a prior composite view already
// rewired this domain), it does nothing and just returns the variable name.
func rewireDomainToVariable(mainGoPath, domainLower string) (varName string, err error) {
	varName = domainLower + "Domain"

	content, err := os.ReadFile(mainGoPath)
	if err != nil {
		return "", err
	}
	str := string(content)

	if strings.Contains(str, varName+" := "+domainLower+".Init(") {
		return varName, nil
	}

	re := regexp.MustCompile(`(?m)^\t` + regexp.QuoteMeta(domainLower) + `\.Init\(([^)]*)\)\.RegisterRoutes\(([^)]*)\)$`)
	loc := re.FindStringSubmatchIndex(str)
	if loc == nil {
		return "", fmt.Errorf("could not find inline wiring line for domain %q in %s (already customized by hand?)", domainLower, mainGoPath)
	}

	initArgs := str[loc[2]:loc[3]]
	routerVar := str[loc[4]:loc[5]]
	replacement := fmt.Sprintf("\t%s := %s.Init(%s)\n\t%s.RegisterRoutes(%s)", varName, domainLower, initArgs, varName, routerVar)

	updated := str[:loc[0]] + replacement + str[loc[1]:]
	if err := os.WriteFile(mainGoPath, []byte(updated), 0644); err != nil {
		return "", err
	}
	return varName, nil
}

// injectCompositeViewMarkers wires a composite view's Init(...) call — which
// takes each source domain's already-wired Usecase instead of a shared db
// handle — into cmd/<project>/main.go's // [justgo:imports] / // [justgo:wire]
// markers.
func injectCompositeViewMarkers(root, modulePath, router, name string, domainVars []string) error {
	var routerVar string
	switch router {
	case "gin":
		routerVar = "r"
	case "fiber":
		routerVar = "app"
	default:
		routerVar = "mux"
	}

	importLines := []string{
		fmt.Sprintf("\t%s \"%s/internal/%s\"", name, modulePath, name),
	}

	args := make([]string, len(domainVars))
	for i, v := range domainVars {
		args[i] = v + ".Usecase"
	}

	wireLines := []string{
		fmt.Sprintf("\t// Wire up %s composite view", name),
		fmt.Sprintf("\t%sDomain := %s.Init(%s)", name, name, strings.Join(args, ", ")),
		fmt.Sprintf("\t%sDomain.RegisterRoutes(%s)", name, routerVar),
	}

	// Imports are order-independent, so the regular top-of-block
	// injectMarkers is fine for those. The wire lines are not: this Init(...)
	// call references domainVars bound by rewireDomainToVariable, so it must
	// be textually ordered *after* those domains' own wiring lines — hence
	// appendWireBlockEnd instead of injectMarkers for the wire half.
	if err := injectMarkers(root, importLines, nil); err != nil {
		return err
	}
	return appendWireBlockEnd(root, wireLines)
}

// appendWireBlockEnd splices wireLines at the END of the accumulated
// "// [justgo:wire]" block — immediately before the first blank line that
// follows the marker — instead of directly after the marker like
// injectMarkers does. Composite views need this ordering: their Init(...)
// call references other domains' already-bound variables, so it must appear
// after those domains' own wiring lines, whatever position those happen to
// be in.
func appendWireBlockEnd(projectRoot string, wireLines []string) error {
	return filepath.Walk(projectRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			name := info.Name()
			if name == ".git" || name == "vendor" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lines := strings.Split(string(content), "\n")

		markerIdx := -1
		for i, line := range lines {
			if strings.Contains(line, "// [justgo:wire]") {
				markerIdx = i
				break
			}
		}
		if markerIdx == -1 {
			return nil
		}

		insertAt := len(lines)
		for i := markerIdx + 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "" {
				insertAt = i
				break
			}
		}

		newLines := make([]string, 0, len(lines)+len(wireLines))
		newLines = append(newLines, lines[:insertAt]...)
		newLines = append(newLines, wireLines...)
		newLines = append(newLines, lines[insertAt:]...)

		if err := os.WriteFile(path, []byte(strings.Join(newLines, "\n")), 0644); err != nil {
			return fmt.Errorf("failed to write modified file %s: %w", path, err)
		}
		fmt.Printf("Injected wire-up code into %s\n", filepath.Base(path))
		return nil
	})
}

// runGenCompositeViewFlow implements `justgo gen view <name> --from=a,b,c`:
// a lightweight package with no model/repository/usecase of its own that
// composes several already-generated domains' data into a single page,
// validating every --from domain exists before touching main.go.
func runGenCompositeViewFlow(root, modulePath, projectName, router, name string, fromDomains []string, cfg *JustGoConfig) {
	nameLower := strings.ToLower(strings.TrimSpace(name))
	if nameLower == "" {
		fmt.Println("Error: invalid view name")
		return
	}
	nameCamel := toCamelCase(nameLower)

	var fromCfg []CompositeFromDomain
	for _, d := range fromDomains {
		initFile := filepath.Join(root, "internal", d, "init.go")
		if _, err := os.Stat(initFile); os.IsNotExist(err) {
			fmt.Printf("Error: domain '%s' (from --from=) has not been generated yet. Run 'justgo gen %s' first.\n", d, d)
			return
		}
		fromCfg = append(fromCfg, CompositeFromDomain{
			Name:     d,
			Camel:    toCamelCase(d),
			ModelPkg: d + "Model",
		})
	}
	if len(fromCfg) == 0 {
		fmt.Println("Error: --from= requires at least one existing domain, e.g. --from=billing,shipping")
		return
	}

	if err := ensureWebUIScaffolded(root, router, projectName, cfg); err != nil {
		fmt.Printf("Error bootstrapping web UI: %v\n", err)
		return
	}

	ccfg := CompositeViewConfig{
		ProjectName: projectName,
		ModulePath:  modulePath,
		Name:        nameLower,
		NameCamel:   nameCamel,
		FromDomains: fromCfg,
	}

	compositeDir := filepath.Join(root, "internal", nameLower)
	for _, sub := range []string{"handler", "view"} {
		if err := os.MkdirAll(filepath.Join(compositeDir, sub), 0755); err != nil {
			fmt.Printf("Error creating directory: %v\n", err)
			return
		}
	}

	type compositeFileSpec struct {
		tmplName string
		destRel  string
	}
	files := []compositeFileSpec{
		{"composite_view", filepath.Join("view", nameLower+"_view.templ")},
		{"composite_handler", filepath.Join("handler", nameLower+"_handler.go")},
		{"composite_init", "init.go"},
		{"composite_routes", "routes.go"},
	}
	for _, f := range files {
		tmplContent, err := readTemplateContent(router, f.tmplName)
		if err != nil {
			fmt.Printf("Error loading %s template: %v\n", f.tmplName, err)
			return
		}
		fullPath := filepath.Join(compositeDir, f.destRel)
		if err := writeTemplate(fullPath, tmplContent, ccfg); err != nil {
			fmt.Printf("Error writing file %s: %v\n", f.destRel, err)
			return
		}
		fmt.Printf("Created: %s\n", filepath.Join("internal", nameLower, f.destRel))
	}

	// Rewrite each source domain's existing throwaway inline wiring into a
	// two-step form so we can reference its already-wired Usecase.
	mainGoPath := filepath.Join(root, "cmd", projectName, "main.go")
	var domainVars []string
	for _, d := range fromCfg {
		varName, err := rewireDomainToVariable(mainGoPath, d.Name)
		if err != nil {
			fmt.Printf("Error rewiring domain '%s': %v\n", d.Name, err)
			return
		}
		domainVars = append(domainVars, varName)
	}

	fmt.Println("Wiring up composite view routes and imports...")
	if err := injectCompositeViewMarkers(root, modulePath, router, nameLower, domainVars); err != nil {
		fmt.Printf("Error wiring up: %v\n", err)
		return
	}

	runTemplGenerate(root)

	fmt.Println("Running go mod tidy...")
	cmdTidy := exec.Command("go", "mod", "tidy")
	cmdTidy.Dir = root
	_ = cmdTidy.Run()

	fmt.Println("Done! Composite view generated and wired up successfully.")
}

func runMockgen(projectRoot, modulePath, domainLower, domainCamel string) {
	mockgenPath, err := exec.LookPath("mockgen")
	if err != nil {
		// mockgen is not in PATH, skip silently
		return
	}

	mocksDir := filepath.Join(projectRoot, "internal", domainLower, "mocks")
	if err := os.MkdirAll(mocksDir, 0755); err != nil {
		fmt.Printf("Warning: failed to create mocks directory: %v\n", err)
		return
	}

	// 1. Generate repository mock
	repoSource := filepath.Join(projectRoot, "internal", domainLower, "repository", domainLower+"_repository.go")
	if _, err := os.Stat(repoSource); err == nil {
		repoDest := filepath.Join(mocksDir, "mock_"+domainLower+"_repository.go")
		cmd := exec.Command(mockgenPath,
			"-source="+repoSource,
			"-destination="+repoDest,
			"-package=mocks",
		)
		cmd.Dir = projectRoot
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Printf("Warning: mockgen repository failed: %s\n", string(out))
		} else {
			fmt.Printf("Generated mock: %s\n", filepath.Join("internal", domainLower, "mocks", "mock_"+domainLower+"_repository.go"))
		}
	}

	// 2. Generate usecase mock
	usecaseSource := filepath.Join(projectRoot, "internal", domainLower, "usecase", domainLower+"_usecase.go")
	if _, err := os.Stat(usecaseSource); err == nil {
		usecaseDest := filepath.Join(mocksDir, "mock_"+domainLower+"_usecase.go")
		cmd := exec.Command(mockgenPath,
			"-source="+usecaseSource,
			"-destination="+usecaseDest,
			"-package=mocks",
		)
		cmd.Dir = projectRoot
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Printf("Warning: mockgen usecase failed: %s\n", string(out))
		} else {
			fmt.Printf("Generated mock: %s\n", filepath.Join("internal", domainLower, "mocks", "mock_"+domainLower+"_usecase.go"))
		}
	}
}

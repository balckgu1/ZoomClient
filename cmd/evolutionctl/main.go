package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"time"

	"zoomClient/experience"
)

// evolutionCLIDeps carries testable, non-global dependencies for the CLI.
// Production defaults use the current working directory and UTC wall clock.
type evolutionCLIDeps struct {
	WorkspaceDir string
	Now          func() time.Time
}

func (d evolutionCLIDeps) currentTime() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

type evolutionCLIClock struct {
	deps evolutionCLIDeps
}

func (c evolutionCLIClock) Now() time.Time {
	return c.deps.currentTime()
}

type cliSuccessEnvelope struct {
	OK      bool   `json:"ok"`
	Command string `json:"command"`
	Data    any    `json:"data"`
}

type cliErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type cliFailureEnvelope struct {
	OK      bool         `json:"ok"`
	Command string       `json:"command"`
	Error   cliErrorBody `json:"error"`
}

type cliFailure struct {
	code    string
	message string
	exit    int
}

type cliFlagValues struct {
	values  map[string]string
	present map[string]bool
}

func (f cliFlagValues) value(name string) string {
	return f.values[name]
}

func (f cliFlagValues) has(name string) bool {
	return f.present[name]
}

type cliCommandResult struct {
	data    any
	failure *cliFailure
	exit    int
}

var (
	cliFailureInvalidArguments = cliFailure{code: "invalid_arguments", message: "invalid command arguments", exit: 2}
	cliFailureInvalidConfig    = cliFailure{code: "invalid_config", message: "configuration rejected", exit: 2}
	cliFailureModeDisabled     = cliFailure{code: "mode_disabled", message: "experience disabled", exit: 2}
	cliFailureScopeRejected    = cliFailure{code: "scope_rejected", message: "scope rejected", exit: 2}
	cliFailureKillSwitch       = cliFailure{code: "kill_switch", message: "kill switch active", exit: 2}
	cliFailureStoreBusy        = cliFailure{code: "store_busy", message: "store busy", exit: 3}
	cliFailureCorruptStore     = cliFailure{code: "corrupt_store", message: "store corrupt", exit: 3}
	cliFailureIO               = cliFailure{code: "io_error", message: "store io failed", exit: 3}
	cliFailureInvalidCapture   = cliFailure{code: "invalid_capture", message: "input rejected", exit: 4}
	cliFailureSensitiveData    = cliFailure{code: "sensitive_data", message: "sensitive data rejected", exit: 4}
	cliFailureIDConflict       = cliFailure{code: "id_conflict", message: "identifier conflict", exit: 4}
	cliFailureInvalidQuery     = cliFailure{code: "invalid_query", message: "query rejected", exit: 4}
	cliFailureNotFound         = cliFailure{code: "not_found", message: "target not found", exit: 4}
	cliFailureInternal         = cliFailure{code: "internal_error", message: "command failed", exit: 3}
)

func main() {
	deps := evolutionCLIDeps{}
	os.Exit(runEvolutionCLI(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, deps))
}

// runEvolutionCLI is the testable CLI seam. It always writes exactly one
// compact JSON envelope plus a trailing newline to stdout, keeps stderr empty,
// and maps all failures to fixed codes/messages and exit codes.
func runEvolutionCLI(args []string, stdin io.Reader, stdout, _ io.Writer, deps evolutionCLIDeps) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if len(args) > 0 && args[0] == "evolve" {
		return runEvolveCLI(args, stdin, stdout, evolveCLIDeps{
			WorkspaceDir: deps.WorkspaceDir,
			Now:          deps.Now,
		})
	}

	command, flagArgs, ok := resolveCLICommand(args)
	if !ok {
		return writeCLIFailure(stdout, "experience", cliFailureInvalidArguments)
	}
	flags, ok := parseCLIFlags(command, flagArgs)
	if !ok {
		return writeCLIFailure(stdout, command, cliFailureInvalidArguments)
	}

	result := executeExperienceCommand(command, flags, stdin, deps)
	if result.failure != nil {
		return writeCLIFailure(stdout, command, *result.failure)
	}
	return writeCLISuccess(stdout, command, result.data, result.exit)
}

func resolveCLICommand(args []string) (command string, flagArgs []string, ok bool) {
	if len(args) < 2 || args[0] != "experience" {
		return "experience", nil, false
	}
	switch args[1] {
	case "capture", "list", "recall", "retire", "status":
		return args[1], args[2:], true
	default:
		return "experience", nil, false
	}
}

var cliSubcommandFlags = map[string][]string{
	"capture": {"file", "config-dir", "project-id"},
	"list":    {"config-dir", "project-id"},
	"recall":  {"query-file", "config-dir", "project-id"},
	"retire":  {"id", "reason", "actor", "config-dir", "project-id"},
	"status":  {"config-dir", "project-id"},
}

var cliSubcommandRequiredFlags = map[string][]string{
	"capture": {"file", "config-dir"},
	"list":    {"config-dir"},
	"recall":  {"query-file", "config-dir"},
	"retire":  {"id", "reason", "actor", "config-dir"},
	"status":  {"config-dir"},
}

func parseCLIFlags(subcommand string, args []string) (cliFlagValues, bool) {
	fs := flag.NewFlagSet("experience", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	allowed := cliSubcommandFlags[subcommand]
	ptrs := make(map[string]*string, len(allowed))
	for _, name := range allowed {
		p := new(string)
		ptrs[name] = p
		fs.StringVar(p, name, "", "")
	}
	if err := fs.Parse(args); err != nil {
		return cliFlagValues{}, false
	}
	if fs.NArg() != 0 {
		return cliFlagValues{}, false
	}

	present := make(map[string]bool, len(allowed))
	fs.Visit(func(f *flag.Flag) {
		present[f.Name] = true
	})
	for _, name := range cliSubcommandRequiredFlags[subcommand] {
		if !present[name] {
			return cliFlagValues{}, false
		}
	}

	values := make(map[string]string, len(allowed))
	for _, name := range allowed {
		values[name] = *ptrs[name]
	}
	return cliFlagValues{values: values, present: present}, true
}

func writeCLIEnvelope(w io.Writer, env any) error {
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}

func writeCLISuccess(w io.Writer, command string, data any, exit int) int {
	env := cliSuccessEnvelope{OK: true, Command: command, Data: data}
	if err := writeCLIEnvelope(w, env); err != nil {
		return cliFailureInternal.exit
	}
	return normalizeCLIExit(exit)
}

func writeCLIFailure(w io.Writer, command string, failure cliFailure) int {
	env := cliFailureEnvelope{
		OK:      false,
		Command: command,
		Error:   cliErrorBody{Code: failure.code, Message: failure.message},
	}
	exit := normalizeCLIExit(failure.exit)
	if writeErr := writeCLIEnvelope(w, env); writeErr != nil {
		return exit
	}
	return exit
}

// normalizeCLIExit keeps every CLI return path inside the DATA_CONTRACTS 7.2
// table {0, 2, 3, 4}. Unexpected exit values become the internal_error exit.
func normalizeCLIExit(exit int) int {
	switch exit {
	case 0, 2, 3, 4:
		return exit
	default:
		return cliFailureInternal.exit
	}
}

func mapCLIError(err error) cliFailure {
	switch {
	case errors.Is(err, experience.ErrInvalidConfig):
		return cliFailureInvalidConfig
	case errors.Is(err, experience.ErrDisabled):
		return cliFailureModeDisabled
	case errors.Is(err, experience.ErrScopeRejected):
		return cliFailureScopeRejected
	case errors.Is(err, experience.ErrKillSwitch):
		return cliFailureKillSwitch
	case errors.Is(err, experience.ErrStoreBusy):
		return cliFailureStoreBusy
	case errors.Is(err, experience.ErrCorruptStore):
		return cliFailureCorruptStore
	case errors.Is(err, experience.ErrIO):
		return cliFailureIO
	case errors.Is(err, experience.ErrSensitiveData):
		return cliFailureSensitiveData
	case errors.Is(err, experience.ErrInvalidCapture):
		return cliFailureInvalidCapture
	case errors.Is(err, experience.ErrIDConflict):
		return cliFailureIDConflict
	case errors.Is(err, experience.ErrInvalidQuery):
		return cliFailureInvalidQuery
	case errors.Is(err, experience.ErrNotFound):
		return cliFailureNotFound
	default:
		return cliFailureInternal
	}
}

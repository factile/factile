package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/remotesource"
)

const materialUsage = `factile material stage --source <uri> --channel <ref> --key <key>
    --file <local-path> --filename <name> --file-format <format> [repeat for each file]
    [--id <material-id> --expected-version <version>]
factile material accept <path> --source <uri> --channel <ref> --key <key>
    --record <file|-> --expected-revision <revision|null> --expected-version <version|null>
    [--move-from <old-path> [--keep-old]]
factile material lookup <material-id> [--source <uri>] [--ref <ref> | --revision <revision>] [--view <id>]
factile material fetch <material-id> --material-version <version> --file <name> --output <new-file>
    [--source <uri>] [--ref <ref> | --revision <revision>] [--view <id>]

Sign in with factile auth login. Use --json for machine-readable receipts.
Capture requires a private factile://publisher/source and a capture grant.
Stage files in manifest order. Use both returned IDs in your complete OKF record.
Submit only the record through Git review for a Git-managed source.
For native acceptance, use a bundle path such as /reports/sales. Supply null
for an absent source head or a new ID. Reuse both IDs for a record correction.
Use a unique key per operation. Retry only identical requests with that key.
Mounted channels allow released history. Pass --ref on a fetch for the head only.
Project snapshots, pinned mounts and resolved references stay at their revision.
Fetch saves one exact filename and version and never overwrites an existing file.`

func runMaterial(ctx context.Context, ws *factile.LocalWorkspace, args []string, global globals, stdin io.Reader, stdout io.Writer) (int, error) {
	if len(args) == 0 || hasHelp(args) || args[0] == "help" {
		return showUsage(stdout, materialUsage)
	}
	op := args[0]
	fs := flag.NewFlagSet("material "+op, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var source, channel, key, id, revision, version, record, move, ref, view, name, output string
	var keep bool
	var paths, names, formats stringListFlag
	fs.StringVar(&source, "source", "", "")
	switch op {
	case "stage", "accept":
		fs.StringVar(&channel, "channel", "", "")
		fs.StringVar(&key, "key", "", "")
		fs.StringVar(&version, "expected-version", "", "")
		if op == "stage" {
			fs.StringVar(&id, "id", "", "")
			fs.Var(&paths, "file", "")
			fs.Var(&names, "filename", "")
			fs.Var(&formats, "file-format", "")
		} else {
			fs.StringVar(&revision, "expected-revision", "", "")
			fs.StringVar(&record, "record", "", "")
			fs.StringVar(&move, "move-from", "", "")
			fs.BoolVar(&keep, "keep-old", false, "")
		}
	case "lookup", "fetch":
		fs.StringVar(&ref, "ref", "", "")
		fs.StringVar(&revision, "revision", "", "")
		fs.StringVar(&view, "view", "", "")
		if op == "fetch" {
			fs.StringVar(&version, "material-version", "", "")
			fs.StringVar(&name, "file", "", "")
			fs.StringVar(&output, "output", "", "")
		}
	default:
		return usage(global, stdout, materialUsage)
	}
	known := map[string]bool{}
	fs.VisitAll(func(f *flag.Flag) { known["--"+f.Name] = f.Name != "keep-old" })
	ordered, err := reorderFlags(args[1:], known)
	if err != nil || fs.Parse(ordered) != nil {
		return usage(global, stdout, materialUsage)
	}
	// A repeated selector or empty fence must not silently change the target.
	seen := map[string]bool{}
	for i := 0; i < len(ordered)-fs.NArg(); i++ {
		option := ordered[i]
		repeat := op == "stage" && (option == "--file" || option == "--filename" || option == "--file-format")
		if _, ok := known[option]; !ok || seen[option] && !repeat {
			return usage(global, stdout, materialUsage)
		}
		seen[option] = true
		if known[option] {
			i++
			if ordered[i] == "" {
				return usage(global, stdout, materialUsage)
			}
		}
	}
	if (op == "stage" || op == "accept") && (source == "" || channel == "" || key == "") {
		return 0, factile.NewError("invalid_request", "Supply --source, --channel and an idempotency --key.")
	}
	if op == "stage" {
		if fs.NArg() != 0 {
			return usage(global, stdout, materialUsage)
		}
		if len(paths) == 0 || len(paths) > remotesource.MaxMaterialFiles || len(names) != len(paths) || len(formats) != len(paths) {
			return 0, factile.NewError("invalid_request", "For each of 1–32 files supply --file, --filename and --file-format in order.")
		}
		if (id == "") != (version == "") {
			return 0, factile.NewError("invalid_request", "To replace files, supply both --id and --expected-version.")
		}
		req := remotesource.MaterialStage{SourceURI: source, Channel: channel, MaterialID: id, ExpectedVersion: version}
		for i, filename := range paths {
			f, err := os.Open(filename)
			if err != nil {
				return 0, factile.NewError(factile.ErrInvalidPath, fmt.Sprintf("Cannot open upload number %d.", i+1))
			}
			defer f.Close()
			req.Files = append(req.Files, remotesource.MaterialFile{File: names[i], Format: formats[i], Content: f})
		}
		result, err := ws.StageMaterial(ctx, req, key)
		if err != nil {
			return 0, err
		}
		if global.structuredOutput() {
			return writeResult(stdout, global, result)
		}
		if !global.Quiet {
			_, err = fmt.Fprintf(stdout, "Staged %s  %s\nUse these IDs in your OKF record. For Git, submit the record through repository review.\n", result.MaterialID, result.MaterialVersion)
		}
		return 0, err
	}
	if fs.NArg() != 1 {
		return usage(global, stdout, materialUsage)
	}
	lookup := remotesource.MaterialLookup{MaterialID: fs.Arg(0), SourceURI: source, Ref: ref, Revision: revision}
	var result remotesource.MaterialLocator
	switch op {
	case "accept":
		if record == "" || revision == "" || version == "" || (keep && move == "") {
			return 0, factile.NewError("invalid_request", "Supply --record, --expected-revision and --expected-version. Use --keep-old only with --move-from.")
		}
		var input io.Reader = stdin
		if record != "-" {
			f, err := os.Open(record)
			if err != nil {
				return 0, factile.NewError(factile.ErrInvalidPath, "Cannot open the OKF record.")
			}
			defer f.Close()
			input = f
		}
		if input == nil {
			return 0, factile.NewError("invalid_request", "Standard input is unavailable.")
		}
		data, readErr := io.ReadAll(io.LimitReader(input, remotesource.MaxMaterialRecordBytes+1))
		if readErr != nil || len(data) > remotesource.MaxMaterialRecordBytes {
			return 0, factile.NewError("invalid_request", "Provide a complete OKF record of at most 5 MiB.")
		}
		req := remotesource.MaterialAcceptance{SourceURI: source, Channel: channel, Path: fs.Arg(0), Record: string(data), MoveFrom: move, KeepOld: keep}
		if revision != "null" {
			req.ExpectedRevision = &revision
		}
		if version != "null" {
			req.ExpectedVersion = &version
		}
		result, err = ws.AcceptMaterial(ctx, req, key)
	case "lookup":
		result, err = ws.LookupMaterial(ctx, lookup, view)
	case "fetch":
		if name == "" || version == "" || output == "" {
			return 0, factile.NewError("invalid_request", "Supply --material-version, --file and --output for one exact file.")
		}
		req := remotesource.MaterialFetch{MaterialLookup: lookup, MaterialVersion: version, File: name}
		n, err := ws.SaveMaterial(ctx, req, view, output)
		if err != nil {
			return 0, err
		}
		if global.structuredOutput() {
			return writeResult(stdout, global, map[string]any{"material_id": lookup.MaterialID, "material_version": version, "file": name, "output": output, "bytes": n})
		}
		if !global.Quiet {
			_, err = fmt.Fprintf(stdout, "Saved %d bytes to %q\n", n, output)
		}
		return 0, err
	}
	if err != nil {
		return 0, err
	}
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	if !global.Quiet {
		_, err = fmt.Fprintf(stdout, "%s%s  %s\nRecord %s\n%s  %s\n", result.SourceURI, result.Path, result.Revision, result.RecordRevision, result.MaterialID, result.MaterialVersion)
	}
	return 0, err
}

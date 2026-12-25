package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/shouhon/checkstamp/internal/input"
	"github.com/shouhon/checkstamp/internal/process"
	"github.com/shouhon/checkstamp/internal/record"
	"github.com/shouhon/checkstamp/internal/version"
)

type runOptions struct {
	label           string
	inputsFrom      string
	inputsFromLabel string
	inputs, command []string
	excludes        []string
	quietOnPass     bool
	tailOnFail      int
	json            bool
	jsonSummary     bool
	jsonChanges     bool
}

type runResult struct {
	SchemaVersion int                `json:"schema_version"`
	Tool          record.Tool        `json:"tool"`
	Command       string             `json:"command"`
	RunID         string             `json:"run_id"`
	Label         *string            `json:"label"`
	Status        string             `json:"status"`
	ChildExitCode *int               `json:"child_exit_code"`
	StartedAt     *time.Time         `json:"started_at"`
	FinishedAt    *time.Time         `json:"finished_at"`
	DurationMS    *int64             `json:"duration_ms"`
	Conditions    *record.Conditions `json:"conditions"`
	Coverage      record.Coverage    `json:"coverage"`
	Before        *input.Snapshot    `json:"before"`
	After         *input.Snapshot    `json:"after"`
	Changes       []input.Change     `json:"changes"`
	Issues        []record.Issue     `json:"issues"`
	Interrupted   bool               `json:"interrupted"`
}

func parseRun(args []string) (options runOptions, valid bool) {
	// --以降の子の引数は、checkstampのオプションとして解釈しない。
	boundary := -1
	for i, arg := range args {
		if arg == "--" {
			boundary = i
			break
		}
	}
	flags := args
	if boundary >= 0 {
		flags, options.command = args[:boundary], args[boundary+1:]
	}
	for _, arg := range flags {
		if arg == "--json" || arg == "--json-summary" || arg == "--json-changes" {
			options.json = true
		}
		if arg == "--json-summary" {
			options.jsonSummary = true
		}
		if arg == "--json-changes" {
			options.jsonChanges = true
		}
	}
	options.tailOnFail = defaultTailOnFailLines
	seenLabel, seenInputsFrom, seenInputsFromLabel, seenQuietOnPass, seenTailOnFail, seenJSON := false, false, false, false, false, false
	for i := 0; i < len(flags); i++ {
		switch flags[i] {
		case "--label", "--input", "--exclude", "--inputs-from-label":
			if i+1 >= len(flags) || flags[i+1] == "" || strings.ContainsRune(flags[i+1], '\x00') || strings.HasPrefix(flags[i+1], "--") {
				return options, false
			}
			i++
			switch flags[i-1] {
			case "--label":
				if seenLabel || strings.TrimSpace(flags[i]) == "" {
					return options, false
				}
				seenLabel, options.label = true, flags[i]
			case "--inputs-from-label":
				if seenInputsFromLabel || strings.TrimSpace(flags[i]) == "" {
					return options, false
				}
				seenInputsFromLabel, options.inputsFromLabel = true, flags[i]
			case "--input":
				options.inputs = append(options.inputs, flags[i])
			default:
				options.excludes = append(options.excludes, flags[i])
			}
		case "--inputs-from":
			if seenInputsFrom || i+1 >= len(flags) || !validRunID(flags[i+1]) {
				return options, false
			}
			i++
			seenInputsFrom, options.inputsFrom = true, flags[i]
		case "--quiet-on-pass":
			if seenQuietOnPass {
				return options, false
			}
			seenQuietOnPass, options.quietOnPass = true, true
		case "--tail-on-fail":
			if seenTailOnFail || i+1 >= len(flags) {
				return options, false
			}
			i++
			value := flags[i]
			if value == "" {
				return options, false
			}
			for _, c := range value {
				if c < '0' || c > '9' {
					return options, false
				}
			}
			lines, err := strconv.Atoi(value)
			if err != nil || lines < minTailOnFailLines || lines > maxTailOnFailLines {
				return options, false
			}
			seenTailOnFail, options.quietOnPass, options.tailOnFail = true, true, lines
		case "--json", "--json-summary", "--json-changes":
			if seenJSON {
				return options, false
			}
			seenJSON = true
		default:
			return options, false
		}
	}
	if boundary < 0 || !seenLabel || (seenInputsFrom && seenInputsFromLabel) || (len(options.inputs) == 0 && !seenInputsFrom && !seenInputsFromLabel) || len(options.command) == 0 || options.command[0] == "" {
		return options, false
	}
	for _, arg := range options.command {
		if strings.ContainsRune(arg, '\x00') {
			return options, false
		}
	}
	return options, true
}

func runCommand(args []string, stdout, stderr io.Writer) int {
	options, valid := parseRun(args)
	result := runResult{
		SchemaVersion: record.SchemaVersion, Tool: record.Tool{Name: "checkstamp", Version: version.String()},
		Command: "run", Status: "unknown", Coverage: record.CoverageLimits(),
		Changes: []input.Change{}, Issues: []record.Issue{},
	}
	finish := func(code int) int {
		if options.json {
			var output any = result
			if options.jsonSummary || options.jsonChanges {
				summary := summaryResult{
					SchemaVersion: result.SchemaVersion, Command: result.Command, RunID: result.RunID,
					Status: result.Status, ChildExitCode: result.ChildExitCode, DurationMS: result.DurationMS,
					ChangeCount: changeCount(result.Changes, result.After != nil), Issues: result.Issues,
					Exclusions: exclusions(result.Before),
				}
				output = summary
				if options.jsonChanges && !options.jsonSummary {
					output = changesResult{summaryResult: summary, Changes: availableChanges(result.Changes, result.After != nil)}
				}
			}
			if err := json.NewEncoder(stdout).Encode(output); err != nil {
				fmt.Fprintln(stderr, "checkstamp: 標準出力へ書き込めませんでした。")
			}
		} else {
			fmt.Fprintf(stderr, "checkstamp: 判定: %s\n", result.Status)
			if result.DurationMS != nil {
				fmt.Fprintf(stderr, "checkstamp: 所要時間: %dms\n", *result.DurationMS)
			}
			if scope := exclusions(result.Before); scope != nil {
				fmt.Fprintf(stderr, "checkstamp: 除外条件（作業ディレクトリ基準）: %q\n", scope.Patterns)
			}
			fmt.Fprintf(stderr, "checkstamp: 保存しない情報: %s\ncheckstamp: 未確認の条件: %s\n", strings.Join(result.Coverage.Omitted, "、"), strings.Join(result.Coverage.Unverified, "、"))
		}
		for _, issue := range result.Issues {
			fmt.Fprintln(stderr, "checkstamp:", issue.Description)
		}
		return code
	}
	fail := func(code int, issue, description string) int {
		if issue == "invalid_arguments" {
			result.Status = "invalid_arguments"
		}
		result.Issues = append(result.Issues, record.Issue{Code: issue, Description: description})
		return finish(code)
	}
	storageFailure := func(code, description string, err error) int {
		result.Issues = append(result.Issues, record.StorageIssue(code, description, err))
		return finish(125)
	}
	if !valid {
		return fail(64, "invalid_arguments", "引数が正しくありません。使い方は --help で確認してください。")
	}
	result.Label = &options.label
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	directory, err := os.Getwd()
	if err != nil {
		return storageFailure("working_directory_unavailable", "作業ディレクトリを確認できませんでした。", err)
	}
	collectInputs, collectExcludes := options.inputs, options.excludes
	inheritedCount := 0
	fromLabel := options.inputsFromLabel != ""
	if options.inputsFrom != "" || fromLabel {
		if len(options.excludes) > 0 {
			if _, err := input.NewExclusions(options.excludes); err != nil {
				return fail(64, "invalid_arguments", inputFailureDescription(err, 0, false))
			}
		}
		roStore, err := record.OpenReadOnly(directory)
		if err != nil {
			if errors.Is(err, record.ErrNoStorage) {
				optionName := "--inputs-from"
				if fromLabel {
					optionName = "--inputs-from-label"
				}
				return storageFailure("inputs_from_unavailable", optionName+" に指定した記録を読み取れませんでした。保存先がまだ作成されていません。子プロセスは起動していません。", err)
			}
			return storageFailure("storage_unavailable", "専用の記録先を読み取り用に開けませんでした。子プロセスは起動していません。", err)
		}
		var source record.Record
		if fromLabel {
			source, err = roStore.LatestByLabel(options.inputsFromLabel)
		} else {
			source, err = roStore.Load(options.inputsFrom)
		}
		roStore.Close()
		if err != nil {
			return storageFailure("inputs_from_unavailable", inputsFromFailureDescription(err, fromLabel), err)
		}
		inheritedCount = len(source.Before.Inputs)
		collectInputs = append(slices.Clone(source.Before.Inputs), options.inputs...)
		collectExcludes = append(slices.Clone(source.Before.ExcludePatterns), options.excludes...)
	}
	before, err := input.Collect(directory, collectInputs, collectExcludes...)
	if err != nil {
		description := inputFailureDescription(err, inheritedCount, fromLabel)
		if errors.Is(err, input.ErrArguments) || errors.Is(err, input.ErrExcluded) || errors.Is(err, input.ErrExcludePattern) || errors.Is(err, input.ErrInputExcluded) {
			return fail(64, "invalid_arguments", description)
		}
		return fail(125, "input_collection_failed", description)
	}
	result.Before = &before
	executable, err := process.Resolve(options.command[0])
	if err != nil {
		return fail(125, "executable_unavailable", "通常の実行ファイルを解決できませんでした。スクリプトは明示的に実行プログラムへ渡してください。")
	}
	store, err := record.Open(directory)
	if err != nil {
		return storageFailure("storage_unavailable", "専用の記録先を保存用に開けませんでした。子プロセスは起動していません。", err)
	}
	defer store.Close()
	run, err := store.Start(options.label, executable, options.command[1:], before)
	if err != nil {
		description := "開始記録を保存できませんでした。"
		switch {
		case errors.Is(err, record.ErrWriteLocation):
			description += "保存先が最初に開いた場所と同じか確認できませんでした。"
		case errors.Is(err, record.ErrWriteFile):
			description = "開始記録のファイルへの保存に失敗しました。"
		}
		return storageFailure("record_start_failed", description+"子プロセスは起動していません。", err)
	}
	result.RunID = run.ID()
	fmt.Fprintln(stderr, "checkstamp: 実行ID:", run.ID())
	childOut, childErr := stdout, stderr
	if options.json {
		childOut = stderr
	}
	var tail *tailBuffer
	if options.quietOnPass {
		tail = newTailBuffer(options.tailOnFail, maxTailBufferBytes)
		childOut, childErr = tail, tail
	}
	flushedTail := false
	flushTail := func() {
		if tail == nil || flushedTail {
			return
		}
		flushedTail = true
		data, truncated := tail.Tail()
		if len(data) == 0 {
			return
		}
		if truncated {
			fmt.Fprintln(stderr, "checkstamp: 子プロセスの出力は末尾の一部だけを表示しました。")
		}
		if _, err := stderr.Write(data); err != nil {
			fmt.Fprintln(stderr, "checkstamp: 子プロセスの出力を転送できませんでした。")
			return
		}
		if data[len(data)-1] != '\n' {
			fmt.Fprintln(stderr)
		}
	}
	child := process.Execute(executable, options.command[1:], directory, childOut, childErr, signals)
	// 起動できなかった場合や終了コードを取得できない場合、開始記録を成功へ置換しない。
	if !child.Started || child.ExitCode == nil {
		if child.Started {
			flushTail()
		}
		if saved, err := store.Load(run.ID()); err == record.ErrIncomplete {
			result = resultFromRecord(saved)
		}
		result.Interrupted = child.Interrupted
		if child.Interrupted {
			result.Issues = append(result.Issues, record.Issue{Code: "interrupted", Description: "中断を受けた事実を確認しました。"})
		}
		return fail(125, "child_start_or_wait_failed", "子プロセスを起動できないか、終了コードを取得できませんでした。完了記録は保存していません。")
	}
	if child.CleanupFailed {
		flushTail()
		if saved, err := store.Load(run.ID()); errors.Is(err, record.ErrIncomplete) {
			result = resultFromRecord(saved)
		}
		result.ChildExitCode, result.Interrupted = child.ExitCode, child.Interrupted
		if child.Interrupted {
			result.Issues = append(result.Issues, record.Issue{Code: "interrupted", Description: "中断を受けた事実を確認しました。"})
		}
		if *child.ExitCode != 0 {
			result.Issues = append(result.Issues, record.Issue{Code: "child_failed", Description: "子プロセスが0以外の終了コードで終了しました。"})
		}
		return fail(*child.ExitCode, "process_cleanup_failed", "管理対象プロセスの終了を確認できませんでした。完了記録は保存していません。")
	}
	after, readErr := input.Recollect(directory, before.Inputs, before.ExcludePatterns...)
	var finalInput *input.Snapshot
	if readErr == nil {
		finalInput = &after
	}
	select {
	case <-signals:
		child.Interrupted = true
	default:
	}
	saved, saveErr := run.Complete(*child.ExitCode, finalInput, child.Interrupted)
	if saved.RunID != "" {
		result = resultFromRecord(saved)
	} else {
		result.ChildExitCode = child.ExitCode
		result.Status = "unknown"
	}
	if saveErr != nil && saved.RunID == "" {
		result.Issues = append(result.Issues, record.Issue{Code: "record_write_failed", Description: "完了記録を保存できませんでした。"})
	}
	if child.Interrupted || *child.ExitCode != 0 {
		flushTail()
	}
	if child.OutputFailed {
		fmt.Fprintln(stderr, "checkstamp: 子プロセスの出力を転送できませんでした。")
	}
	return finish(*child.ExitCode)
}

func inputsFromFailureDescription(err error, fromLabel bool) string {
	if fromLabel {
		switch {
		case errors.Is(err, record.ErrLabelNotFound):
			return "--inputs-from-label に一致する記録が見つかりませんでした。子プロセスは起動していません。"
		case errors.Is(err, record.ErrIncomplete):
			return "--inputs-from-label に一致する最新の記録は未完了のため入力を引き継げません。子プロセスは起動していません。"
		case errors.Is(err, record.ErrLatestAmbiguous):
			return "保存先に破損・未対応・読取不能または名前不正の記録があるため、--inputs-from-label の最新記録を安全に特定できません。list で確認するか --inputs-from で実行IDを指定してください。子プロセスは起動していません。"
		default:
			return "--inputs-from-label の記録を読み取れませんでした。子プロセスは起動していません。"
		}
	}
	switch {
	case errors.Is(err, record.ErrIncomplete):
		return "--inputs-from に指定した記録は未完了のため入力を引き継げません。子プロセスは起動していません。"
	case errors.Is(err, record.ErrSchema):
		return "--inputs-from に指定した記録の保存形式には対応していません。子プロセスは起動していません。"
	case errors.Is(err, record.ErrCorrupt):
		return "--inputs-from に指定した記録が破損しているため入力を引き継げません。子プロセスは起動していません。"
	default:
		return "--inputs-from に指定した記録を読み取れませんでした。子プロセスは起動していません。"
	}
}

func inputFailureDescription(err error, inheritedCount int, fromLabel bool) string {
	if errors.Is(err, input.ErrExcludePattern) {
		return "--exclude は作業ディレクトリ基準の / 区切りで指定してください。*・?・文字クラスと、構成要素全体の ** が使えます。子プロセスは起動していません。"
	}
	subject := "入力"
	var failure *input.Error
	if errors.As(err, &failure) {
		if failure.Index <= inheritedCount {
			if fromLabel {
				subject = "--inputs-from-label で引き継いだ入力"
			} else {
				subject = "--inputs-from で引き継いだ入力"
			}
		} else {
			subject = fmt.Sprintf("%d番目の --input ", failure.Index-inheritedCount)
		}
	}
	var reason string
	switch {
	case errors.Is(err, input.ErrArguments):
		reason = "は作業ディレクトリ内の相対パスで指定してください。"
	case errors.Is(err, input.ErrExcluded):
		reason = "に管理領域を直接指定することはできません。"
	case errors.Is(err, input.ErrInputExcluded):
		reason = "は除外条件に含まれています。明示した入力は除外できません。"
	case errors.Is(err, input.ErrMissing):
		reason = "の対象が存在しません。"
	case errors.Is(err, input.ErrUnsupported):
		reason = "に未対応の入力があります。リンク・再解析ポイント・特殊ファイル、または大文字小文字だけが異なる名前には対応していません。"
	case errors.Is(err, input.ErrRead):
		reason = "の種類または内容を読み取れませんでした。"
	default:
		reason = "を収集できませんでした。"
	}
	return subject + reason + "子プロセスは起動していません。"
}

func resultFromRecord(saved record.Record) runResult {
	return runResult{
		SchemaVersion: saved.SchemaVersion, Tool: saved.Tool, Command: saved.Command, RunID: saved.RunID,
		Label: &saved.Label, Status: saved.Status, ChildExitCode: saved.ChildExitCode,
		StartedAt: &saved.StartedAt, FinishedAt: saved.FinishedAt, DurationMS: record.DurationMS(&saved.StartedAt, saved.FinishedAt),
		Conditions: &saved.Conditions, Coverage: saved.Coverage, Before: &saved.Before, After: saved.After,
		Changes: saved.Changes, Issues: saved.Issues, Interrupted: saved.Interrupted,
	}
}

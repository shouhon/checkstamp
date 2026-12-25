package record

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shouhon/checkstamp/internal/input"
	"github.com/shouhon/checkstamp/internal/version"
	"github.com/shouhon/checkstamp/internal/workspace"
)

const ownerName = "owner"
const ownerContent = "checkstamp storage\nschema_version: 1\n"
const maxRecordBytes = 64 << 20

// ErrWriteLocation は保存先が最初に開いた場所と同じか確認できないことを示す。
var ErrWriteLocation = fmt.Errorf("%w: 保存先の同一性を確認できませんでした。", ErrWrite)

// ErrWriteFile は記録ファイルの作成・書き込み・置換に失敗したことを示す。
var ErrWriteFile = fmt.Errorf("%w: 記録ファイルへの保存に失敗しました。", ErrWrite)

// Store は所有確認済みの保存先。Openを除いてディレクトリの作成はしない。
type Store struct {
	root      *os.Root // 保存できる場合だけ保持する。
	reader    *readHandle
	working   os.FileInfo
	storage   os.FileInfo
	directory string
}

// Run は新規実行の保存権限を持つ。1件につき完了保存は一度だけ行う。
type Run struct {
	store     *Store
	record    Record
	mu        sync.Mutex
	completed bool
}

// OpenReadOnly は既存の専用保存先を開く。ファイルやディレクトリを作らない。
func OpenReadOnly(directory string) (*Store, error) {
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return nil, failure(ErrRead, "open_workdir", err)
	}
	working, err := openWorkingDirectory(absolute)
	if err != nil {
		return nil, failure(ErrRead, "open_workdir", err)
	}
	defer working.Close()
	storage, err := openChild(working, ".checkstamp", true)
	if err == syscall.ERROR_FILE_NOT_FOUND {
		return nil, failure(ErrNoStorage, "open_storage", err)
	}
	if err != nil {
		return nil, failure(ErrOwnership, "open_storage", err)
	}
	defer storage.Close()
	owner, err := openChild(storage, ownerName, false)
	if err != nil {
		return nil, failure(ErrOwnership, "read_owner", err)
	}
	if err := verifyOwner(owner.File); err != nil {
		return nil, err
	}
	runs, err := openChild(storage, "runs", true)
	if err != nil {
		return nil, failure(ErrOwnership, "open_runs", err)
	}
	return &Store{reader: runs, working: working.info, storage: storage.info, directory: absolute}, nil
}

func verifyOwner(owner *os.File) error {
	data, readErr := io.ReadAll(io.LimitReader(owner, int64(len(ownerContent)+1)))
	if err := errors.Join(readErr, owner.Close()); err != nil {
		return failure(ErrOwnership, "read_owner", err)
	}
	if string(data) != ownerContent {
		return failure(ErrOwnership, "verify_owner", errOwnerMismatch)
	}
	return nil
}

// Open は専用の保存先を用意する。既存の未所有ディレクトリは空でも利用しない。
func Open(directory string) (*Store, error) {
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return nil, failure(ErrRead, "open_workdir", err)
	}
	working, err := os.OpenRoot(absolute)
	if err != nil {
		return nil, failure(ErrRead, "open_workdir", err)
	}
	defer working.Close()
	err = working.Mkdir(".checkstamp", 0700)
	created := err == nil
	if !created && !errors.Is(err, os.ErrExist) {
		return nil, failure(ErrWrite, "create_storage", err)
	}
	storage, err := workspace.OpenDir(working, ".checkstamp")
	if err != nil {
		return nil, failure(ErrOwnership, "open_storage", err)
	}
	defer storage.Close()
	workingInfo, err := working.Stat(".")
	if err != nil {
		return nil, failure(ErrRead, "verify_identity", err)
	}
	storageInfo, err := storage.Stat(".")
	if err != nil {
		return nil, failure(ErrOwnership, "verify_identity", err)
	}
	if created {
		f, err := workspace.OpenFile(storage, ownerName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, failure(ErrWrite, "create_owner", err)
		}
		_, writeErr := io.WriteString(f, ownerContent)
		if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
			return nil, failure(ErrWrite, "create_owner", err)
		}
	}
	owner, err := workspace.OpenFile(storage, ownerName, os.O_RDONLY, 0)
	if err != nil {
		return nil, failure(ErrOwnership, "read_owner", err)
	}
	if err := verifyOwner(owner); err != nil {
		return nil, err
	}
	if err := storage.Mkdir("runs", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, failure(ErrWrite, "create_runs", err)
	}
	runs, err := workspace.OpenDir(storage, "runs")
	if err != nil {
		return nil, failure(ErrOwnership, "open_runs", err)
	}
	return &Store{root: runs, working: workingInfo, storage: storageInfo, directory: absolute}, nil
}

// Close は保存先のハンドルを閉じる。以降の読取・保存は失敗する。
func (s *Store) Close() error {
	if s.reader != nil {
		return s.reader.Close()
	}
	return s.root.Close()
}

func randomID() (string, error) {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", ErrWrite
	}
	return hex.EncodeToString(data[:]), nil
}

// Start は衝突しない実行IDで開始記録を保存する。成功してから子プロセスを起動する。
func (s *Store) Start(label, executable string, args []string, before input.Snapshot) (*Run, error) {
	if s.root == nil {
		return nil, ErrWrite
	}
	if err := s.checkLocation(ErrWriteLocation); err != nil {
		return nil, err
	}
	id, err := randomID()
	if err != nil {
		return nil, err
	}
	// 呼出し元のスライス変更で、保存済みの開始条件が変わらないよう複製する。
	before.Inputs = slices.Clone(before.Inputs)
	before.ExcludePatterns = slices.Clone(before.ExcludePatterns)
	before.Entries = slices.Clone(before.Entries)
	before.Excluded = slices.Clone(before.Excluded)
	r := Record{
		SchemaVersion: SchemaVersion, Tool: Tool{"checkstamp", version.String()}, Command: "run",
		RunID: id, Label: label, Phase: "started", StartedAt: time.Now().UTC(),
		Conditions: Conditions{s.directory, executable, HashArguments(args)}, Coverage: CoverageLimits(),
		Before: before, Changes: []input.Change{},
	}
	r.Status, r.Issues = outcome(r)
	if err := validate(r); err != nil {
		return nil, err
	}
	// 本番パスを先に0バイトで作成せず、一時ファイルへ全量保存してから排他的に公開する。
	if err := s.write(r, true); err != nil {
		return nil, err
	}
	return &Run{store: s, record: r}, nil
}

// ID は保存済みの実行IDを返す。
func (r *Run) ID() string {
	return r.record.RunID
}

// Complete は終了コードと実行後の一覧を保存する。afterがnilなら読取不成立として記録する。
func (r *Run) Complete(exitCode int, after *input.Snapshot, interrupted bool) (Record, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.completed {
		return Record{}, ErrWrite
	}
	next := r.record
	next.Phase = "completed"
	now := time.Now().UTC()
	next.FinishedAt, next.ChildExitCode = &now, &exitCode
	next.After, next.Interrupted = after, interrupted
	if after != nil {
		next.Changes = input.Diff(next.Before, *after)
	}
	next.Status, next.Issues = outcome(next)
	if err := validate(next); err != nil {
		return Record{}, err
	}
	if err := r.store.write(next, false); err != nil {
		next.Status = "unknown"
		next.Issues = append(next.Issues, StorageIssue("record_write_failed", "完了記録を保存できませんでした。", err))
		return next, err
	}
	r.completed = true
	return next, nil
}

func (s *Store) write(r Record, createOnly bool) error {
	if err := s.checkLocation(ErrWriteLocation); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil || len(data) >= maxRecordBytes {
		return ErrWrite
	}
	suffix, err := randomID()
	if err != nil {
		return err
	}
	name := "." + r.RunID + "-" + suffix + ".tmp"
	createOp := "write_record"
	if createOnly {
		createOp = "create_record"
	}
	f, err := workspace.OpenFile(s.root, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return failure(ErrWriteFile, createOp, err)
	}
	defer s.root.Remove(name)
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return failure(ErrWriteFile, "write_record", err)
	}
	target := r.RunID + ".json"
	if createOnly {
		// 既存記録を上書きしない名前変更で、全量保存済みの記録だけを原子的に公開する。
		dir, err := s.checkedRuns(ErrWriteLocation)
		if err != nil {
			return err
		}
		renameErr := renameExclusive(dir, name, target)
		dir.Close()
		if renameErr != nil {
			return failure(ErrWriteFile, "create_record", renameErr)
		}
	} else {
		// 同じディレクトリ内で名前を置換し、読取側へ書きかけのJSONを公開しない。
		if err := s.root.Rename(name, target); err != nil {
			return failure(ErrWriteFile, "replace_record", err)
		}
	}
	return s.checkLocation(ErrWriteLocation)
}

// 読取・保存の都度、名前から開き直した正規の保存先と保持中の実体を照合する。
// 読取には照合したハンドルをそのまま使い、列挙位置を別の呼出しと共有しない。
func (s *Store) checkedRuns(kind error) (*readHandle, error) {
	current, err := OpenReadOnly(s.directory)
	if err != nil {
		return nil, failure(kind, "verify_identity", err)
	}
	var held os.FileInfo
	if s.reader != nil {
		held, err = s.reader.Stat()
	} else {
		held, err = s.root.Stat(".")
	}
	if err == nil && (!os.SameFile(s.working, current.working) ||
		!os.SameFile(s.storage, current.storage) || !os.SameFile(held, current.reader.info)) {
		err = errIdentityMismatch
	}
	if err != nil {
		current.Close()
		return nil, failure(kind, "verify_identity", err)
	}
	return current.reader, nil
}

func (s *Store) checkLocation(kind error) error {
	dir, err := s.checkedRuns(kind)
	if err != nil {
		return err
	}
	if err := dir.Close(); err != nil {
		return failure(kind, "verify_identity", err)
	}
	return nil
}

// Load は形式・必須情報・判定の整合性を検査する。未完了時だけ記録とErrIncompleteを返す。
func (s *Store) Load(id string) (Record, error) {
	if !validID(id) {
		return Record{}, ErrID
	}
	dir, err := s.checkedRuns(ErrRead)
	if err != nil {
		return Record{}, err
	}
	f, err := openChild(dir, id+".json", false)
	dir.Close()
	if err != nil {
		return Record{}, failure(ErrRead, "read_record", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxRecordBytes))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return Record{}, failure(ErrRead, "read_record", err)
	}
	if len(data) >= maxRecordBytes {
		return Record{}, ErrCorrupt
	}
	if !json.Valid(data) || !uniqueJSON(data) {
		return Record{}, ErrCorrupt
	}
	var header struct {
		SchemaVersion int `json:"schema_version"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return Record{}, ErrCorrupt
	}
	if header.SchemaVersion > 0 && header.SchemaVersion != 1 && header.SchemaVersion != SchemaVersion {
		return Record{}, ErrSchema
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return Record{}, ErrCorrupt
	}
	shape := reflect.TypeOf(Record{})
	if len(fields) != shape.NumField() {
		return Record{}, ErrCorrupt
	}
	for i := 0; i < shape.NumField(); i++ {
		key := shape.Field(i).Tag.Get("json")
		value, ok := fields[key]
		if !ok || string(value) == "null" && key != "after" && key != "finished_at" && key != "child_exit_code" {
			return Record{}, ErrCorrupt
		}
	}
	if header.SchemaVersion == 1 {
		// 形式1では除外条件を解釈しない。形式2の条件を版だけ変えて黙って捨てない。
		for _, key := range []string{"before", "after"} {
			var snapshot map[string]json.RawMessage
			if err := json.Unmarshal(fields[key], &snapshot); err != nil {
				return Record{}, ErrCorrupt
			}
			if _, exists := snapshot["exclude_patterns"]; exists {
				return Record{}, ErrCorrupt
			}
		}
	}
	var r Record
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return Record{}, ErrCorrupt
	}
	if err := validate(r); err != nil {
		return Record{}, err
	}
	// 保存形式の問題欄は code と description だけ。出力専用の診断欄は空値でも拒否する。
	if len(r.Issues) != 0 {
		var issues []map[string]json.RawMessage
		if err := json.Unmarshal(fields["issues"], &issues); err != nil {
			return Record{}, ErrCorrupt
		}
		for _, issue := range issues {
			if len(issue) != 2 || issue["code"] == nil || issue["description"] == nil {
				return Record{}, ErrCorrupt
			}
		}
	}
	if r.RunID != id || !stringsEqualDirectory(r.Conditions.WorkingDirectory, s.directory) {
		return Record{}, ErrCorrupt
	}
	if err := s.checkLocation(ErrRead); err != nil {
		return Record{}, err
	}
	if r.Phase != "completed" {
		return r, ErrIncomplete
	}
	return r, nil
}

func stringsEqualDirectory(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// 同じキーを複数持つJSONは、読み手によって意味が変わるため受け付けない。
func uniqueJSON(data []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(data))
	var value func() bool
	value = func() bool {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return true
		}
		switch delim {
		case '{':
			keys := make(map[string]bool)
			for decoder.More() {
				token, err := decoder.Token()
				key, ok := token.(string)
				if err != nil || !ok || keys[key] {
					return false
				}
				keys[key] = true
				if !value() {
					return false
				}
			}
		case '[':
			for decoder.More() {
				if !value() {
					return false
				}
			}
		default:
			return false
		}
		_, err = decoder.Token()
		return err == nil
	}
	if !value() {
		return false
	}
	_, err := decoder.Token()
	return err == io.EOF
}

// Package pendingenvs は、conftest/hcl/root/decl.json の宣言 pending_envs（立ち上げの終わっていない env）を読み、そのうち root が
// まだ無い env を求めます。宣言の意味と、段の判定は conftest/hcl/root/README.md が持つ。
package pendingenvs

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

const (
	// DeclFile は、宣言の、リポジトリ直下からの位置。
	DeclFile = "conftest/hcl/root/decl.json"
	rootKey  = "root_decl"
	declKey  = "pending_envs"
)

// ErrDecl は、宣言を読めないか、宣言の形か root の組が誤っていること。
var ErrDecl = xerrors.New("❌ 立ち上げの終わっていない env の宣言を読めません")

// Members は、名指せる env（メンバーの env。ADR-0604 決定1）。
func Members() []string { return []string{"security", "log-archive", "dev", "stg", "prd"} }

// Envs は、宣言 pending_envs の読み取りの結果。
type Envs struct {
	// Pending は、宣言に鍵が無ければ空。
	Pending []string
	// Unplaced は、Pending のうち、workload root と identity root のどちらも無い env。
	Unplaced []string
}

// Placed は、envs から Unplaced の env を除いて、順を変えずに返す。
func (e Envs) Placed(envs []string) []string {
	return slices.DeleteFunc(slices.Clone(envs), func(env string) bool { return slices.Contains(e.Unplaced, env) })
}

// Read は、リポジトリ直下 root の宣言を readFile で読み、env の root の有無を readDir で見る。直下に通常のファイルの .tf が在れば、root が在る（root.rego と同じ。リンクは hcl-input が拒む）。宣言を読めない、鍵が在るのに Members の名前の重複の無い空でない配列で
// ない、名指した env の root が片方だけ在る、root の有無を確かめられない —— はどれも [ErrDecl]。黙って空に読むと、root の無い env を
// 呼び出し元が落とし、黙って広く読むと、在るはずの env が検査から外れる。
func Read(readFile func(string) ([]byte, error), readDir func(string) ([]fs.DirEntry, error), root string) (Envs, error) {
	pending, err := declared(readFile, root)
	if err != nil {
		return Envs{}, err
	}

	out := Envs{Pending: pending}

	for _, env := range pending {
		placed, err := PlacedRoots(readDir, root, env)
		if err != nil {
			return Envs{}, xerrors.Join(ErrDecl, err)
		}

		switch placed {
		case 0:
			out.Unplaced = append(out.Unplaced, env)
		case 1:
			return Envs{}, xerrors.Wrapf(ErrDecl, "%s の %s の root が片方だけ在ります", declKey, env)
		}
	}

	return out, nil
}

// PlacedRoots は、env の workload root と identity root のうち、リポジトリ直下 root の木に在るものの数を返します。在るとする条件は [Read]
// と同じ。
func PlacedRoots(readDir func(string) ([]fs.DirEntry, error), root, env string) (int, error) {
	placed := 0

	for _, dir := range []string{path.Join("env", env), path.Join("env", env, "identity")} {
		entries, err := readDir(path.Join(root, dir))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0, err
		}

		if slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".tf") }) {
			placed++
		}
	}

	return placed, nil
}

func declared(readFile func(string) ([]byte, error), root string) ([]string, error) {
	raw, err := readFile(path.Join(root, DeclFile))
	if err != nil {
		return nil, xerrors.Join(ErrDecl, err)
	}

	// struct で受けると、大文字と小文字だけが違う鍵も読む。
	var outer, v map[string]json.RawMessage
	if err := json.Unmarshal(raw, &outer); err != nil {
		return nil, xerrors.Join(ErrDecl, err)
	}

	if inner, ok := outer[rootKey]; ok {
		if err := json.Unmarshal(inner, &v); err != nil {
			return nil, xerrors.Join(ErrDecl, err)
		}
	}

	if len(v) == 0 {
		return nil, xerrors.Wrapf(ErrDecl, "%s に %s がありません", DeclFile, rootKey)
	}

	value, given := v[declKey]
	if !given {
		return nil, nil
	}

	var envs []string
	if err := json.Unmarshal(value, &envs); err != nil {
		return nil, xerrors.Join(ErrDecl, err)
	}

	unique := slices.Compact(slices.Sorted(slices.Values(envs)))
	if len(envs) == 0 || len(unique) != len(envs) ||
		slices.ContainsFunc(envs, func(env string) bool { return !slices.Contains(Members(), env) }) {
		return nil, xerrors.Wrapf(ErrDecl, "%s が、メンバーの env の名前の、重複の無い空でない配列ではありません", declKey)
	}

	return envs, nil
}

// Package pendingenvs は、conftest/hcl/root/decl.json の宣言 pending_envs（立ち上げの終わっていない env）を読み、そのうち root が
// まだ無い env を求めます。宣言の意味と、段の判定は conftest/hcl/root/README.md が持つ。
package pendingenvs

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"

	"scripts/lib/xerrors"
)

const (
	// DeclFile は、宣言の、リポジトリ直下からの位置。
	DeclFile = "conftest/hcl/root/decl.json"
	declKey  = "pending_envs"
	// backendFile は、どの root も持つファイル（root.rego の RT201）。root が在るかは、これが在るかで見る。
	backendFile = "backend.tf"
)

// ErrDecl は、宣言を読めないか、宣言の形か root の組が誤っていること。
var ErrDecl = xerrors.New("❌ 立ち上げの終わっていない env の宣言を読めません")

// Members は、名指せる env（メンバーの env。ADR-0604 決定1）。
func Members() []string { return []string{"security", "log-archive", "dev", "stg", "prd"} }

// Envs は、宣言 pending_envs の読み取りの結果。
type Envs struct {
	// Pending は、宣言が名指す env。宣言に鍵が無ければ空。
	Pending []string
	// Unplaced は、Pending のうち、workload root と identity root のどちらも無い env。
	Unplaced []string
}

// Placed は、envs から Unplaced の env を除いて、順を変えずに返す。
func (e Envs) Placed(envs []string) []string {
	return slices.DeleteFunc(slices.Clone(envs), func(env string) bool { return slices.Contains(e.Unplaced, env) })
}

// Read は、リポジトリ直下 root の宣言を readFile で読む。宣言を読めない、鍵が在るのに Members の名前の重複の無い空でない配列で
// ない、名指した env の root が片方だけ在る、root の有無を確かめられない —— はどれも [ErrDecl]。黙って空に読むと、root の無い env を
// 呼び出し元が落とし、黙って広く読むと、在るはずの env が検査から外れる。
func Read(readFile func(string) ([]byte, error), root string) (Envs, error) {
	pending, err := declared(readFile, root)
	if err != nil {
		return Envs{}, err
	}

	out := Envs{Pending: pending}

	for _, env := range pending {
		placed := 0

		for _, dir := range []string{path.Join("env", env), path.Join("env", env, "identity")} {
			_, err := readFile(path.Join(root, dir, backendFile))

			switch {
			case err == nil:
				placed++
			case !errors.Is(err, fs.ErrNotExist):
				return Envs{}, xerrors.Join(ErrDecl, err)
			}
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

func declared(readFile func(string) ([]byte, error), root string) ([]string, error) {
	raw, err := readFile(path.Join(root, DeclFile))
	if err != nil {
		return nil, xerrors.Join(ErrDecl, err)
	}

	var v struct {
		RootDecl map[string]json.RawMessage `json:"root_decl"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, xerrors.Join(ErrDecl, err)
	}

	if len(v.RootDecl) == 0 {
		return nil, xerrors.Wrap(ErrDecl, DeclFile+" に root_decl がありません")
	}

	value, given := v.RootDecl[declKey]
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

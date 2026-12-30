// Package auditstage は、組織を1つの env ずつ立ち上げる間に、監査の証跡の保管庫と書き手がどこまで置かれたかを、木から求めます。
// env の段（未配置・引き継ぎ中・終わった）の意味は conftest/hcl/root/README.md が持つ。
package auditstage

import (
	"io/fs"
	"slices"

	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

// Stage は、保管庫と書き手の段です。
type Stage string

const (
	// Complete は、立ち上げの途中の env が無い木。
	Complete Stage = "完成の木"
	// Vault は、保管庫と Config の受けの Bucket だけが在り、管理アカウントの書き手がまだ無い段。
	Vault Stage = "保管庫だけの段"
	// Config は、GuardDuty の受けの Bucket と管理アカウントの Config を足した段。組織の trail はまだ無い。
	Config Stage = "管理アカウントの Config を足した段"
	// Trail は、組織の trail を持つ security を置いた段。
	Trail Stage = "security を置いた段"
	// Reader は、保管庫の読み手を足した段。dev・stg・prd はこの段で置く。
	Reader Stage = "読み手を足した段"
)

const (
	vaultEnv = "log-archive"
	trailEnv = "security"
)

// ErrStage は、段を決められないか、宣言と root の組がどの段にも当たらないこと。
var ErrStage = xerrors.New("立ち上げの段を決められません")

// Tree は、木の宣言と root から読んだ、env ごとの立ち上げの進みです。
type Tree struct {
	complete       bool
	placed, closed []string
}

// Facts は、保管庫を呼ぶ workload root の宣言から、呼ぶ側が読む値です。
type Facts struct {
	// GuardDuty は、GuardDuty の書き手を渡すか。Reader は、読み手のアカウントを渡すか。
	GuardDuty, Reader bool
}

// Read は、リポジトリ直下 root の木を読みます。宣言 pending_envs が無ければ、readDir を呼ばずに完成の木とします。宣言を読めない、
// env の root が片方だけ在る、pending_envs に無い env の root がそろわない —— はどれも [ErrStage] です。
func Read(readFile func(string) ([]byte, error), readDir func(string) ([]fs.DirEntry, error), root string) (Tree, error) {
	envs, err := pendingenvs.Read(readFile, readDir, root)
	if err != nil {
		return Tree{}, xerrors.Join(ErrStage, err)
	}

	if len(envs.Pending) == 0 {
		return Tree{complete: true}, nil
	}

	t := Tree{placed: envs.Placed(pendingenvs.Members())}

	for _, env := range t.placed {
		if slices.Contains(envs.Pending, env) {
			continue
		}

		n, err := pendingenvs.PlacedRoots(readDir, root, env)
		if err != nil {
			return Tree{}, xerrors.Join(ErrStage, err)
		}

		if n != 2 {
			return Tree{}, xerrors.Wrapf(ErrStage, "%s の root が2つそろっていないのに、pending_envs に載っていません", env)
		}

		t.closed = append(t.closed, env)
	}

	return t, nil
}

// Placed は、env の root が在るかを返します。完成の木と、メンバーでない env（管理アカウント）では常に true です。
func (t Tree) Placed(env string) bool {
	return t.complete || slices.Contains(t.placed, env) || !slices.Contains(pendingenvs.Members(), env)
}

// Stage は、f を渡す木の段を返します。どの段にも当たらなければ [ErrStage] で、近い段には読み替えません。
func (t Tree) Stage(f Facts) (Stage, error) {
	if t.complete {
		return Complete, nil
	}

	if !t.Placed(vaultEnv) {
		return "", xerrors.Wrap(ErrStage, vaultEnv+" の root がまだありません")
	}

	if !f.GuardDuty {
		return t.vaultStage(f)
	}

	if !slices.Contains(t.closed, vaultEnv) {
		return "", xerrors.Wrap(ErrStage, vaultEnv+" の立ち上げが終わる前に、GuardDuty の書き手を渡しています")
	}

	if f.Reader {
		if !slices.Contains(t.closed, trailEnv) {
			return "", xerrors.Wrap(ErrStage, trailEnv+" の立ち上げが終わる前に、保管庫の読み手を渡しています")
		}

		return Reader, nil
	}

	if env := t.placedBeyond(vaultEnv, trailEnv); env != "" {
		return "", xerrors.Wrap(ErrStage, "保管庫の読み手を渡す前に、"+env+" の root を置いています")
	}

	if t.Placed(trailEnv) {
		return Trail, nil
	}

	return Config, nil
}

// vaultStage は、GuardDuty の書き手を渡さない木の段を返します。
func (t Tree) vaultStage(f Facts) (Stage, error) {
	if f.Reader {
		return "", xerrors.Wrap(ErrStage, "GuardDuty の書き手を渡す前に、保管庫の読み手を渡しています")
	}

	if env := t.placedBeyond(vaultEnv); env != "" {
		return "", xerrors.Wrap(ErrStage, "GuardDuty の書き手を渡す前に、"+env+" の root を置いています")
	}

	return Vault, nil
}

// placedBeyond は、allowed のほかに root の在るメンバーの env の1つを返します。無ければ空です。
func (t Tree) placedBeyond(allowed ...string) string {
	for _, env := range t.placed {
		if !slices.Contains(allowed, env) {
			return env
		}
	}

	return ""
}

package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"scripts/lib/checksdecl"
	"scripts/lib/xerrors"
)

// fileFuncs は、第1引数のファイルを読む Terraform の関数。fileset は、第1引数のディレクトリを第2引数の pattern で読む。
var fileFuncs = []string{"file", "fileexists", "filebase64", "filebase64sha256", "filebase64sha512", "filemd5", "filesha1", "filesha256", "filesha512", "templatefile"}

const filesetFunc = "fileset"

// tfRefs は、Terraform のファイルの式が読むファイルを集めます。
type tfRefs struct {
	known map[string]string
	refs  map[string]string
	msgs  []string
}

// terraformRefs は、Terraform の木の .tf とテンプレートと、tests が真ならテスト（.tftest.hcl）の式が読むファイルを、読む側の
// ファイルとともに返します。読むファイルを字面から決められない式と、追跡していないファイルを読む式は、文で返す。構文として読めないファイルは
// errUnreadable。
func terraformRefs(repo string, tracked []string, tests bool) (refs map[string]string, msgs []string, err error) {
	r := &tfRefs{known: checksdecl.TrackedNames(tracked), refs: map[string]string{}}
	for _, f := range tracked {
		if !slices.ContainsFunc(checksdecl.TerraformTrees(), func(t checksdecl.TerraformTree) bool { return strings.HasPrefix(f, t.Dir+"/") }) {
			continue
		}
		isTest := strings.HasSuffix(f, ".tftest.hcl")
		if !strings.HasSuffix(f, ".tf") && !strings.HasSuffix(f, ".tftpl") && (!isTest || !tests) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(f)))
		if err != nil {
			return nil, nil, xerrors.Wrapf(errUnreadable, "%v", err)
		}
		// テストの式は、テストの置き場 tests/ の親を作業ディレクトリと path.module にする。
		dir := path.Dir(f)
		if isTest {
			dir = strings.TrimSuffix(dir, "/tests")
		}
		if err := r.read(f, dir, raw, isTest); err != nil {
			return nil, nil, err
		}
	}
	return r.refs, r.msgs, nil
}

// read は、ファイル f の式を読みます。dir は path.module、cwd は相対のパスを dir から引けるか。
func (r *tfRefs) read(f, dir string, raw []byte, cwd bool) error {
	var node hclsyntax.Node
	var diags hcl.Diagnostics
	if strings.HasSuffix(f, ".tftpl") {
		node, diags = hclsyntax.ParseTemplate(raw, f, hcl.InitialPos)
	} else {
		var file *hcl.File
		if file, diags = hclsyntax.ParseConfig(raw, f, hcl.InitialPos); !diags.HasErrors() {
			body, ok := file.Body.(*hclsyntax.Body)
			if !ok {
				return xerrors.Wrapf(errUnreadable, "%s を HCL として読めません", f)
			}
			node = body
		}
	}
	if diags.HasErrors() {
		return xerrors.Wrapf(errUnreadable, "%s: %v", f, diags)
	}
	w := &refWalker{r: r, file: f, dir: dir, cwd: cwd}
	_ = hclsyntax.Walk(node, w)
	return nil
}

// refWalker は、1つのファイルの式を辿ります。loops は、囲む for の変数を外側から並べたもの。
type refWalker struct {
	r         *tfRefs
	file, dir string
	cwd       bool
	loops     []loopVars
	// fors は、囲む for そのもの。for の変数は、回す並びの式では束縛されていない。
	fors []loopVars
}

// loopVars は、for 1つの変数の名前です。fileset は、値が fileset の結果の要素か。
type loopVars struct {
	key, val string
	fileset  bool
}

// fromFileset は、変数 name の最も内側の束縛が、fileset の結果の要素かを返します。
func (w *refWalker) fromFileset(name string) bool {
	for _, l := range slices.Backward(w.loops) {
		if name == l.key || name == l.val {
			return l.fileset
		}
	}
	return false
}

func (w *refWalker) Enter(n hclsyntax.Node) hcl.Diagnostics {
	switch v := n.(type) {
	case *hclsyntax.ForExpr:
		c, ok := v.CollExpr.(*hclsyntax.FunctionCallExpr)
		w.fors = append(w.fors, loopVars{key: v.KeyVar, val: v.ValVar, fileset: ok && c.Name == filesetFunc})
	case hclsyntax.ChildScope:
		w.loops = append(w.loops, w.fors[len(w.fors)-1])
	case *hclsyntax.FunctionCallExpr:
		w.call(v)
	}
	return nil
}

func (w *refWalker) Exit(n hclsyntax.Node) hcl.Diagnostics {
	switch n.(type) {
	case *hclsyntax.ForExpr:
		w.fors = w.fors[:len(w.fors)-1]
	case hclsyntax.ChildScope:
		w.loops = w.loops[:len(w.loops)-1]
	}
	return nil
}

func (w *refWalker) call(c *hclsyntax.FunctionCallExpr) {
	name := strings.TrimPrefix(c.Name, "core::")
	at := fmt.Sprintf("%s:%d", w.file, c.StartRange().Start.Line)
	switch {
	case name == filesetFunc:
		w.fileset(c, at)
	case slices.Contains(fileFuncs, name) && len(c.Args) > 0:
		if t, ok := c.Args[0].(*hclsyntax.ScopeTraversalExpr); ok && len(t.Traversal) == 1 && w.fromFileset(t.Traversal.RootName()) {
			return // fileset の側で確かめる
		}
		p, ok := w.resolve(c.Args[0])
		if !ok {
			w.r.msgs = append(w.r.msgs, at+": "+name+" が読むファイルを字面から決められません")
			return
		}
		n, ok := w.r.known[p]
		if !ok || strings.HasSuffix(n, "/") {
			w.r.msgs = append(w.r.msgs, fmt.Sprintf("%s: %s が読む %s は追跡しているファイルではありません", at, name, p))
			return
		}
		w.r.add(n, at)
	}
}

func (r *tfRefs) add(name, at string) {
	if r.refs[name] == "" {
		r.refs[name] = at
	}
}

// fileset は、fileset の呼び出しが、検査が読む拡張子のファイルだけに当たることを確かめます。いま在るファイルでなく pattern の
// 形で決める —— 在るファイルで決めると、次に足す md を読む式が通る。
func (w *refWalker) fileset(c *hclsyntax.FunctionCallExpr, at string) {
	if len(c.Args) == 2 {
		dir, ok := w.resolve(c.Args[0])
		pat, lit := literal(c.Args[1])
		if ok && lit {
			for _, t := range checksdecl.TerraformTrees() {
				if (dir == t.Dir || strings.HasPrefix(dir, t.Dir+"/")) && slices.ContainsFunc(t.Exts, func(e string) bool { return strings.HasSuffix(pat, "."+e) }) {
					return
				}
			}
		}
	}
	w.r.msgs = append(w.r.msgs, at+": fileset が読むファイルを、検査が読む拡張子だけと決められません")
}

// resolve は、式 e が指すパスを、リポジトリ直下からのパスにします。字面と、先頭の ${path.module} だけを解く。
func (w *refWalker) resolve(e hclsyntax.Expression) (string, bool) {
	if s, ok := literal(e); ok {
		if !w.cwd || path.IsAbs(s) {
			return "", false
		}
		return path.Join(w.dir, s), true
	}
	if isPathModule(e) {
		return w.dir, true
	}
	t, ok := e.(*hclsyntax.TemplateExpr)
	if !ok || len(t.Parts) != 2 || !isPathModule(t.Parts[0]) {
		return "", false
	}
	s, ok := literal(t.Parts[1])
	if !ok || !strings.HasPrefix(s, "/") {
		return "", false
	}
	return path.Join(w.dir, s), true
}

func isPathModule(e hclsyntax.Expression) bool {
	if w, ok := e.(*hclsyntax.TemplateWrapExpr); ok {
		e = w.Wrapped
	}
	t, ok := e.(*hclsyntax.ScopeTraversalExpr)
	if !ok || len(t.Traversal) != 2 || t.Traversal.RootName() != "path" {
		return false
	}
	a, ok := t.Traversal[1].(hcl.TraverseAttr)
	return ok && a.Name == "module"
}

// literal は、式 e が補間の無い文字列なら、その値を返します。
func literal(e hclsyntax.Expression) (string, bool) {
	switch v := e.(type) {
	case *hclsyntax.TemplateExpr:
		if len(v.Parts) == 1 {
			return literal(v.Parts[0])
		}
	case *hclsyntax.LiteralValueExpr:
		if v.Val.Type().FriendlyName() == "string" && !v.Val.IsNull() {
			return v.Val.AsString(), true
		}
	}
	return "", false
}

package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"scripts/lib/atomicwrite"
	"scripts/lib/toolrun"
	"scripts/lib/workdir"
	"scripts/lib/xerrors"
)

// 外の道具を起動する段。引数は段ごとに固定で、変わる値は作業ディレクトリの compose.yaml と標準入力で渡す。
const (
	stepEpoch   = "epoch"
	stepCreate  = "create"
	stepCopyIn  = "copy-in"
	stepUp      = "up"
	stepCopyOut = "copy-out"
	stepDown    = "down"
)

const (
	drawWork = "tmp/arch-portal/draw"
	service  = "draw"
	// nobody は、イメージの中の利用者（docker/tools/Dockerfile の portal_tools の USER）。
	nobody    = 65534
	pidsLimit = 1024
	// drawnSuffix は、TerraVision が --outfile の名前に足す接尾辞。
	drawnSuffix = ".dot.svg"
	imageSuffix = ".svg"
	// edgeClass は、Graphviz の SVG の中の、線1本の要素の class。
	edgeClass = "edge"
	stopGrace = 10 * time.Second
)

// drawScript は、図に出る入力のパスを短くするため、材料のディレクトリで走らせる。
const drawScript = `set -eu
cd /work/in
for f in *` + graphSuffix + `; do
	n="${f%` + graphSuffix + `}"
	terravision draw --source "$f" --annotate "$n` + annotationSuffix + `" --format svg --outfile "/work/out/$n"
done`

var (
	errDocker = xerrors.New("❌ 描くコンテナを扱えません")
	errDraw   = xerrors.New("❌ 図を描けません")
)

var imageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// toolFunc は、作業ディレクトリ dir と環境 env で、段 step の道具を組み立てます。
type toolFunc func(ctx context.Context, dir string, env []string, step string) *exec.Cmd

func command(ctx context.Context, dir string, env []string, step string) *exec.Cmd {
	var cmd *exec.Cmd
	switch step {
	case stepEpoch:
		cmd = exec.CommandContext(ctx, "git", "show", "--no-patch", "--format=%ct", "HEAD")
	case stepCreate:
		cmd = exec.CommandContext(ctx, "docker", "compose", "create", "--pull", "never")
	case stepCopyIn:
		// 標準入力の tar を、その uid・gid のまま展開する。
		cmd = exec.CommandContext(ctx, "docker", "compose", "cp", "-a", "-", service+":/work/in")
	case stepUp:
		cmd = exec.CommandContext(ctx, "docker", "compose", "up", "--no-recreate", "--no-build", "--pull", "never",
			"--no-log-prefix", "--exit-code-from", service, service)
	case stepCopyOut:
		cmd = exec.CommandContext(ctx, "docker", "compose", "cp", service+":/work/out/.", "out")
	case stepDown:
		cmd = exec.CommandContext(ctx, "docker", "compose", "down")
	default:
		cmd = exec.CommandContext(ctx, "false")
	}
	cmd.Dir, cmd.Env = dir, env
	// 中断では SIGTERM を送り、docker が自分の子を止めてから終われるようにする。
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = stopGrace

	return cmd
}

// runDraw は、graphs の図の材料をイメージ iidfile で描き、out に `<usecase>.svg` を書きます。描けた画像の集合が材料と
// ちょうど一致しなければ、何も書かない。先に、材料の検査が見本を見分けられることを確かめる。
func runDraw(ctx context.Context, d deps, graphs, iidfile, out string) error {
	if err := checkSelf(d.samples); err != nil {
		return err
	}
	image, err := readImage(filepath.Join(d.root, iidfile))
	if err != nil {
		return err
	}
	lines, input, err := drawInput(filepath.Join(d.root, graphs))
	if err != nil {
		return err
	}
	epoch, err := commitEpoch(ctx, d)
	if err != nil {
		return err
	}
	dir, err := workdir.Recreate(d.root, drawWork)
	if err != nil {
		return xerrors.Join(errDocker, err)
	}
	if err := writeCompose(dir, image, epoch); err != nil {
		return err
	}
	if err := drawInContainer(ctx, d, dir, input); err != nil {
		return err
	}
	images, err := readImages(filepath.Join(dir, "out"), lines)
	if err != nil {
		return err
	}
	dst, err := workdir.Recreate(d.root, out)
	if err != nil {
		return xerrors.Join(errUsage, err)
	}
	changes := map[string]string{}
	for n, body := range images {
		changes[filepath.Join(dst, n+imageSuffix)] = body
	}
	if err := atomicwrite.Apply(changes, filePerm); err != nil {
		return err
	}
	fmt.Fprintf(d.out, "✅ %s draw: 図 %d 件を描き、%s に書きました\n", toolName, len(images), out)

	return nil
}

func readImage(file string) (string, error) {
	raw, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return "", xerrors.Join(errInput, xerrors.Wrap(err, file))
	}
	id := strings.TrimSpace(string(raw))
	if !imageID.MatchString(id) {
		return "", xerrors.Wrapf(errInput, "%s の中身 %q は、イメージの ID ではありません", file, id)
	}

	return id, nil
}

const inputTar = "材料の tar"

// drawInput は、dir の図の材料の usecase の名前と、コンテナへ渡す tar を返します。graph と注釈が対になっていなければ落とす。
func drawInput(dir string) (lines map[string]int, input []byte, err error) {
	found, err := filepath.Glob(filepath.Join(dir, "*"+graphSuffix))
	if err != nil || len(found) == 0 {
		return nil, nil, xerrors.Wrapf(errInput, "%s に、描く図の材料が1つもありません", dir)
	}
	notes, err := filepath.Glob(filepath.Join(dir, "*"+annotationSuffix))
	if err != nil || len(notes) != len(found) {
		return nil, nil, xerrors.Wrapf(errInput, "%s の graph %d 件と注釈 %d 件が、対になっていません", dir, len(found), len(notes))
	}
	if lines, err = readLines(filepath.Join(dir, pagesFile)); err != nil {
		return nil, nil, err
	}
	if len(lines) != len(found) {
		return nil, nil, xerrors.Wrapf(errInput, "%s の図 %d 件と graph %d 件が合いません", pagesFile, len(lines), len(found))
	}
	slices.Sort(found)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, g := range found {
		name := strings.TrimSuffix(filepath.Base(g), graphSuffix)
		if _, ok := lines[name]; !ok {
			return nil, nil, xerrors.Wrapf(errInput, "%s に、図 %s がありません", pagesFile, name)
		}
		for _, suffix := range []string{graphSuffix, annotationSuffix} {
			raw, err := fs.ReadFile(os.DirFS(dir), name+suffix)
			if err != nil {
				return nil, nil, xerrors.Join(errInput, xerrors.Wrap(err, name))
			}
			// 描いた物と検査した物が同じだと言えるよう、渡すバイト列そのものを見る。
			if err := checkMaterial(name+suffix, raw); err != nil {
				return nil, nil, err
			}
			h := &tar.Header{Typeflag: tar.TypeReg, Name: name + suffix, Uid: nobody, Gid: nobody, Mode: 0o400, Size: int64(len(raw))}
			if err := tw.WriteHeader(h); err != nil {
				return nil, nil, xerrors.Wrap(err, inputTar)
			}
			if _, err := tw.Write(raw); err != nil {
				return nil, nil, xerrors.Wrap(err, inputTar)
			}
		}
	}

	return lines, buf.Bytes(), xerrors.Wrap(tw.Close(), inputTar)
}

// commitEpoch は、図に出る時刻を HEAD の commit の時刻に固定するための値です。
func commitEpoch(ctx context.Context, d deps) (string, error) {
	res, err := toolrun.Run(d.tool(ctx, d.root, d.environ, stepEpoch))
	if err != nil {
		return "", xerrors.Wrap(err, "git show")
	}
	epoch := strings.TrimSpace(res.Stdout)
	if _, perr := strconv.ParseInt(epoch, 10, 64); res.Code != 0 || perr != nil {
		return "", xerrors.Wrapf(errInput, "HEAD の commit の時刻を読めません（終了コード %d、出力 %q）", res.Code, epoch)
	}

	return epoch, nil
}

// writeCompose は、dir に、網につながず capability も持たないコンテナの compose.yaml を書きます。project の名前は dir から
// 決め、作業ディレクトリごとに分ける。
func writeCompose(dir, image, epoch string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return xerrors.Join(errDocker, xerrors.Wrap(err, dir))
	}
	sum := sha256.Sum256([]byte(abs))
	raw, err := yaml.Marshal(map[string]any{
		"name": "arch-portal-" + hex.EncodeToString(sum[:])[:16],
		"services": map[string]any{service: map[string]any{
			"image":        image,
			"network_mode": "none",
			"cap_drop":     []string{"ALL"},
			"security_opt": []string{"no-new-privileges:true"},
			"pids_limit":   pidsLimit,
			"environment":  map[string]string{"SOURCE_DATE_EPOCH": epoch},
			// compose は値の `$` を補間する。
			"command": []string{"sh", "-c", strings.ReplaceAll(drawScript, "$", "$$")},
		}},
	})
	if err != nil {
		return xerrors.Join(errDocker, xerrors.Wrap(err, "compose.yaml"))
	}

	return atomicwrite.Apply(map[string]string{filepath.Join(dir, "compose.yaml"): string(raw)}, filePerm)
}

// drawInContainer は、dir の compose.yaml のコンテナへ input を写し、描いた画像を dir の out へ取り出します。失敗の経路でも
// コンテナを消す。
func drawInContainer(ctx context.Context, d deps, dir string, input []byte) (err error) {
	env := slices.DeleteFunc(slices.Clone(d.environ), func(kv string) bool { return strings.HasPrefix(kv, "COMPOSE_") })
	step := func(ctx context.Context, name string, stdin io.Reader) error {
		cmd := d.tool(ctx, dir, env, name)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, d.log, d.log
		code, err := toolrun.Exec(cmd)
		if err != nil {
			return xerrors.Join(errDocker, xerrors.Wrap(err, name))
		}
		if code == 0 {
			return nil
		}
		kind := errDocker
		if name == stepUp {
			kind = errDraw
		}

		return xerrors.Wrapf(kind, "%s が終了コード %d で終わりました", name, code)
	}
	defer func() {
		// 中断の後でも消す。
		if derr := step(context.WithoutCancel(ctx), stepDown, nil); derr != nil {
			err = xerrors.Join(err, derr)
		}
	}()
	if err := os.MkdirAll(filepath.Join(dir, "out"), 0o750); err != nil {
		return xerrors.Join(errDocker, err)
	}
	for _, s := range []struct {
		name  string
		stdin io.Reader
	}{{stepCreate, nil}, {stepCopyIn, bytes.NewReader(input)}, {stepUp, nil}, {stepCopyOut, nil}} {
		if err := step(ctx, s.name, s.stdin); err != nil {
			return err
		}
	}

	return nil
}

// readLines は、ページの材料 file から、図にする usecase ごとの線の数を返します。
func readLines(file string) (map[string]int, error) {
	raw, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return nil, xerrors.Join(errInput, xerrors.Wrap(err, file))
	}
	var pages []page
	if err := json.Unmarshal(raw, &pages); err != nil {
		return nil, xerrors.Wrapf(errInput, "%s を解釈できません: %v", file, err)
	}
	out := map[string]int{}
	for _, p := range pages {
		if p.Form != formDiagram {
			continue
		}
		if _, ok := out[p.Name]; ok {
			return nil, xerrors.Wrapf(errInput, "%s に、図 %s が2つあります", file, p.Name)
		}
		out[p.Name] = p.Lines
	}

	return out, nil
}

// readImages は、dir の画像を usecase の名前ごとに返します。画像の集合か、図の中の線の数が lines と違えば落とす ——
// TerraVision は、種類の組によっては線を黙って描かない。
func readImages(dir string, lines map[string]int) (map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, xerrors.Join(errDraw, xerrors.Wrap(err, dir))
	}
	out := map[string]string{}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), drawnSuffix)
		want, known := lines[name]
		if !ok || !e.Type().IsRegular() || !known {
			return nil, xerrors.Wrapf(errDraw, "描いた画像に、材料に無い %s があります", e.Name())
		}
		raw, err := fs.ReadFile(os.DirFS(dir), e.Name())
		if err != nil {
			return nil, xerrors.Join(errDraw, xerrors.Wrap(err, e.Name()))
		}
		got, err := countEdges(raw)
		if err != nil {
			return nil, xerrors.Wrapf(errDraw, "%s が SVG ではありません: %v", e.Name(), err)
		}
		if got != want {
			return nil, xerrors.Wrapf(errDraw, "%s の線が %d 本です（宣言から %d 本を期待）", e.Name(), got, want)
		}
		out[name] = string(raw)
	}
	for n := range lines {
		if _, ok := out[n]; !ok {
			return nil, xerrors.Wrapf(errDraw, "%s の図ができていません", n)
		}
	}

	return out, nil
}

// countEdges は、SVG svg の中の線の要素を数えます。最後まで読めないか、最上位が svg の1つでなければ誤り。
func countEdges(svg []byte) (int, error) {
	n, depth, done := 0, 0, false
	for dec := xml.NewDecoder(bytes.NewReader(svg)); ; {
		tok, err := dec.Token()
		if xerrors.Is(err, io.EOF) && done {
			return n, nil
		}
		if err != nil {
			return 0, err
		}
		switch el := tok.(type) {
		case xml.StartElement:
			if depth == 0 && (done || el.Name.Local != "svg") {
				return 0, xerrors.Wrapf(errDraw, "最上位に <%s> があります", el.Name.Local)
			}
			depth++
			if slices.Contains(el.Attr, xml.Attr{Name: xml.Name{Local: "class"}, Value: edgeClass}) {
				n++
			}
		case xml.EndElement:
			depth--
			done = depth == 0
		}
	}
}

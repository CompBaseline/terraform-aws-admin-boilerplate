package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"scripts/lib/toolrun"
)

const testImage = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fakeTool は、段の名前ごとの shell の1行で外の道具を差し替えます。書いていない段は何もせずに成功する。
type fakeTool struct {
	scripts map[string]string
	steps   []string
	envs    map[string][]string
	cancel  context.CancelFunc
}

func (f *fakeTool) command(ctx context.Context, dir string, env []string, step string) *exec.Cmd {
	f.steps = append(f.steps, step)
	if f.envs == nil {
		f.envs = map[string][]string{}
	}
	f.envs[step] = env
	if f.cancel != nil && step == stepUp {
		f.cancel()
	}
	script := f.scripts[step]
	if script == "" {
		script = "true"
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Dir, cmd.Env = dir, slices.Concat(env, []string{"PATH=" + os.Getenv("PATH")})

	return cmd
}

const drawAB = `echo '<svg><g class="edge"></g>a</svg>' > out/a.dot.svg; echo '<svg>b</svg>' > out/b.dot.svg`

// pagesAB は、drawAB の図と合うページの材料です。
const pagesAB = `[{"name": "a", "form": "diagram", "lines": 1}, {"name": "b", "form": "diagram"}, {"name": "c", "form": "table"}]`

func goodTool() *fakeTool {
	return &fakeTool{scripts: map[string]string{stepEpoch: "echo 1798412718", stepCopyIn: "cat > in.tar", stepCopyOut: drawAB}}
}

func drawRoot(t *testing.T) string {
	t.Helper()
	root := gitRoot(t)
	for _, n := range []string{"a", "b"} {
		put(t, root, "tmp/graphs/"+n+graphSuffix, `"graph `+n+`"`)
		put(t, root, "tmp/graphs/"+n+annotationSuffix, `"notes `+n+`"`)
	}
	put(t, root, "tmp/graphs/pages.json", pagesAB)
	put(t, root, "tmp/image.iid", testImage+"\n")
	put(t, root, "tmp/images/before", "前の回の画像")

	return root
}

func untar(t *testing.T, raw []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	for tr := tar.NewReader(bytes.NewReader(raw)); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		require.NoError(t, err)
		assert.Equal(t, nobody, h.Uid)
		body, err := io.ReadAll(tr)
		require.NoError(t, err)
		out[h.Name] = string(body)
	}
}

func Test_command(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		for step, want := range map[string]string{
			stepEpoch:   "git show --no-patch --format=%ct HEAD",
			stepCreate:  "docker compose create --pull never",
			stepCopyIn:  "docker compose cp -a - draw:/work/in",
			stepUp:      "docker compose up --no-recreate --no-build --pull never --no-log-prefix --exit-code-from draw draw",
			stepCopyOut: "docker compose cp draw:/work/out/. out",
			stepDown:    "docker compose down",
		} {
			t.Run(step, func(t *testing.T) {
				t.Parallel()
				cmd := command(t.Context(), "d", []string{"A=1"}, step)
				assert.Equal(t, want, strings.Join(cmd.Args, " "))
				assert.Equal(t, "d", cmd.Dir)
				assert.Equal(t, []string{"A=1"}, cmd.Env)
				assert.Equal(t, stopGrace, cmd.WaitDelay)
			})
		}
		t.Run("中断では、SIGTERM で終わらせる", func(t *testing.T) {
			t.Parallel()
			cmd := command(t.Context(), "", nil, stepDown)
			p, err := os.StartProcess("/bin/sleep", []string{"sleep", "60"}, &os.ProcAttr{})
			require.NoError(t, err)
			cmd.Process = p
			require.NoError(t, cmd.Cancel())
			state, err := p.Wait()
			require.NoError(t, err)
			status, ok := state.Sys().(syscall.WaitStatus)
			require.True(t, ok)
			assert.Equal(t, syscall.SIGTERM, status.Signal())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("知らない段は、必ず失敗するコマンドにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []string{"false"}, command(t.Context(), "", nil, "none").Args)
		})
	})
}

func Test_runDraw(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("描いた画像を usecase の名前で置き、前の画像を残さない", func(t *testing.T) {
			t.Parallel()
			root := drawRoot(t)
			var out bytes.Buffer
			require.NoError(t, runDraw(t.Context(), deps{root: root, out: &out, log: io.Discard, tool: goodTool().command, samples: samples()}, "tmp/graphs", "tmp/image.iid", "tmp/images"))
			assert.Contains(t, out.String(), "図 2 件を描き")
			got, err := os.ReadFile(filepath.Join(root, "tmp/images/a.svg"))
			require.NoError(t, err)
			assert.Equal(t, "<svg><g class=\"edge\"></g>a</svg>\n", string(got))
			entries, err := os.ReadDir(filepath.Join(root, "tmp/images"))
			require.NoError(t, err)
			assert.Len(t, entries, 2)
			work := filepath.Join(root, drawWork)
			s := readCompose(t, work).Services[service]
			assert.Equal(t, testImage, s["image"])
			assert.Equal(t, map[string]any{"SOURCE_DATE_EPOCH": "1798412718"}, s["environment"])
			input, err := os.ReadFile(filepath.Join(work, "in.tar"))
			require.NoError(t, err)
			assert.Len(t, untar(t, input), 4)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("見本を見分けられなければ落ち、道具を動かさず、前の画像に触らない", func(t *testing.T) {
			t.Parallel()
			root := drawRoot(t)
			put(t, root, "tmp/images/old.svg", "前の画像")
			tool := func(context.Context, string, []string, string) *exec.Cmd {
				t.Error("外部コマンドを動かしました")
				return nil
			}
			bad := append(samples(), sample{"通ってしまう悪い見本", valueAccount, func() error { return nil }})
			err := runDraw(t.Context(), deps{root: root, out: io.Discard, log: io.Discard, tool: tool, samples: bad}, "none", "tmp/image.iid", "tmp/images")
			require.ErrorIs(t, err, errSelf)
			require.ErrorContains(t, err, "通ってしまう悪い見本")
			got, readErr := os.ReadFile(filepath.Join(root, "tmp/images/old.svg"))
			require.NoError(t, readErr)
			assert.Equal(t, "前の画像", string(got))
			assert.NoDirExists(t, filepath.Join(root, drawWork))
		})
		for _, c := range []struct {
			name, graphs, iid, out string
			step, script           string
			want                   error
		}{
			{"イメージの ID が無い", "tmp/graphs", "none", "tmp/images", "", "", errInput},
			{"材料が無い", "none", "tmp/image.iid", "tmp/images", "", "", errInput},
			{"commit の時刻が読めない", "tmp/graphs", "tmp/image.iid", "tmp/images", stepEpoch, "exit 128", errInput},
			{"描く道具が落ちる", "tmp/graphs", "tmp/image.iid", "tmp/images", stepUp, "exit 3", errDraw},
			{"線が足りない", "tmp/graphs", "tmp/image.iid", "tmp/images", stepCopyOut, "for n in a b; do echo '<svg/>' > out/$n.dot.svg; done", errDraw},
			{"画像が足りない", "tmp/graphs", "tmp/image.iid", "tmp/images", stepCopyOut, "true", errDraw},
			{"出力先が tmp の外", "tmp/graphs", "tmp/image.iid", "docs", "", "", errUsage},
		} {
			t.Run(c.name+"なら落ち、前の画像に触らない", func(t *testing.T) {
				t.Parallel()
				root, f := drawRoot(t), goodTool()
				if c.step != "" {
					f.scripts[c.step] = c.script
				}
				err := runDraw(t.Context(), deps{root: root, out: io.Discard, log: io.Discard, tool: f.command, samples: samples()}, c.graphs, c.iid, c.out)
				require.ErrorIs(t, err, c.want)
				assert.Equal(t, map[string]string{"before": "前の回の画像"}, tree(t, filepath.Join(root, "tmp/images")))
			})
		}
	})
}

func Test_readImage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("前後の空白を除いた ID を返す", func(t *testing.T) {
			t.Parallel()
			got, err := readImage(filepath.Join(drawRoot(t), "tmp/image.iid"))
			require.NoError(t, err)
			assert.Equal(t, testImage, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for name, body := range map[string]string{"空": "", "タグ": "portal-tools", "桁の足りない ID": testImage[:70]} {
			t.Run(name+"なら落ちる", func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				put(t, root, "iid", body)
				_, err := readImage(filepath.Join(root, "iid"))
				require.ErrorIs(t, err, errInput)
			})
		}
		t.Run("ファイルが無ければ落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := readImage(filepath.Join(t.TempDir(), "none"))
			require.ErrorIs(t, err, errInput)
		})
	})
}

func Test_drawInput(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("graph と注釈だけを、イメージの利用者の持ち物で tar にする", func(t *testing.T) {
			t.Parallel()
			lines, input, err := drawInput(filepath.Join(drawRoot(t), "tmp/graphs"))
			require.NoError(t, err)
			assert.Equal(t, map[string]int{"a": 1, "b": 0}, lines)
			assert.Equal(t, map[string]string{
				"a.tvg.json": `"graph a"`, "a.annotation.json": `"notes a"`, "b.tvg.json": `"graph b"`, "b.annotation.json": `"notes b"`,
			}, untar(t, input))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("材料に禁じる値が在れば、コンテナへ渡さずに落ちる", func(t *testing.T) {
			t.Parallel()
			for _, suffix := range []string{graphSuffix, annotationSuffix} {
				root := drawRoot(t)
				put(t, root, "tmp/graphs/b"+suffix, `{"arn:aws:s3:::x": []}`)
				_, input, err := drawInput(filepath.Join(root, "tmp/graphs"))
				require.ErrorIs(t, err, errValue)
				assert.Empty(t, input)
			}
		})
		t.Run("材料が壊れているか、確かめる値が無ければ、コンテナへ渡さずに落ちる", func(t *testing.T) {
			t.Parallel()
			for _, suffix := range []string{graphSuffix, annotationSuffix} {
				for _, body := range []string{"{", "{}"} {
					root := drawRoot(t)
					put(t, root, "tmp/graphs/b"+suffix, body)
					_, input, err := drawInput(filepath.Join(root, "tmp/graphs"))
					require.ErrorIs(t, err, errInput)
					assert.Empty(t, input)
				}
			}
		})
		t.Run("名前だけ在って開けない材料なら落ちる", func(t *testing.T) {
			t.Parallel()
			for _, suffix := range []string{graphSuffix, annotationSuffix} {
				root := drawRoot(t)
				file := filepath.Join(root, "tmp/graphs/b"+suffix)
				require.NoError(t, os.Remove(file))
				require.NoError(t, os.Mkdir(file, 0o750))
				_, input, err := drawInput(filepath.Join(root, "tmp/graphs"))
				require.ErrorIs(t, err, errInput)
				assert.Empty(t, input)
			}
		})
		t.Run("graph が1つも無ければ落ちる", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			put(t, root, "pages.json", "[]")
			_, _, err := drawInput(root)
			require.ErrorIs(t, err, errInput)
		})
		const pageA = `[{"name": "a", "form": "diagram"}]`
		for name, c := range map[string]struct {
			pages string
			extra []string
		}{
			"対になる注釈が無い":      {pageA, nil},
			"対になる graph が無い": {pageA, []string{"a" + annotationSuffix, "b" + annotationSuffix}},
			"注釈の名前が違う":       {pageA, []string{"b" + annotationSuffix}},
			"ページの材料に図が多い":    {pagesAB, []string{"a" + annotationSuffix}},
			"ページの材料に図が無い":    {`[{"name": "a", "form": "table"}]`, []string{"a" + annotationSuffix}},
			"ページの材料の図の名前が違う": {`[{"name": "x", "form": "diagram"}]`, []string{"a" + annotationSuffix}},
			"ページの材料が壊れている":   {"{", []string{"a" + annotationSuffix}},
		} {
			t.Run(name+"なら落ちる", func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				put(t, root, "a"+graphSuffix, "{}")
				put(t, root, pagesFile, c.pages)
				for _, n := range c.extra {
					put(t, root, n, "{}")
				}
				_, _, err := drawInput(root)
				require.ErrorIs(t, err, errInput)
			})
		}
	})
}

func Test_readLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("図だけの線の数を返す", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			put(t, root, pagesFile, pagesAB)
			got, err := readLines(filepath.Join(root, pagesFile))
			require.NoError(t, err)
			assert.Equal(t, map[string]int{"a": 1, "b": 0}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ファイルが無ければ落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := readLines(filepath.Join(t.TempDir(), pagesFile))
			require.ErrorIs(t, err, errInput)
		})
		for name, body := range map[string]string{
			"途中で切れている":     `[{"name": "a", "form": "diagram"}`,
			"線の無い同じ図が2つ在る": `[{"name": "a", "form": "diagram"}, {"name": "a", "form": "diagram", "lines": 1}]`,
			"同じ図が2つ在る":     `[{"name": "a", "form": "diagram", "lines": 1}, {"name": "a", "form": "diagram"}]`,
		} {
			t.Run(name+"なら落ちる", func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				put(t, root, pagesFile, body)
				_, err := readLines(filepath.Join(root, pagesFile))
				require.ErrorIs(t, err, errInput)
			})
		}
	})
}

func Test_commitEpoch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("時刻の数字だけを返す", func(t *testing.T) {
			t.Parallel()
			got, err := commitEpoch(t.Context(), deps{root: t.TempDir(), tool: goodTool().command})
			require.NoError(t, err)
			assert.Equal(t, "1798412718", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for name, script := range map[string]string{"git が落ちる": "echo 1; exit 128", "数でない": "echo x", "何も出ない": "true"} {
			t.Run(name+"なら落ちる", func(t *testing.T) {
				t.Parallel()
				f := &fakeTool{scripts: map[string]string{stepEpoch: script}}
				_, err := commitEpoch(t.Context(), deps{root: t.TempDir(), tool: f.command})
				require.ErrorIs(t, err, errInput)
			})
		}
		t.Run("git を起動できなければ落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := commitEpoch(t.Context(), deps{root: filepath.Join(t.TempDir(), "none"), tool: goodTool().command})
			require.ErrorIs(t, err, toolrun.ErrTool)
		})
	})
}

type composeFile struct {
	Name     string                    `yaml:"name"`
	Services map[string]map[string]any `yaml:"services"`
}

func readCompose(t *testing.T, dir string) composeFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "compose.yaml"))
	require.NoError(t, err)
	var c composeFile
	require.NoError(t, yaml.Unmarshal(raw, &c))

	return c
}

func Test_writeCompose(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("コンテナは、網・capability・mount を持たない", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			require.NoError(t, writeCompose(dir, testImage, "1798412718"))
			s := readCompose(t, dir).Services[service]
			assert.Equal(t, map[string]any{
				"command": []any{"sh", "-c", "set -eu\ncd /work/in\nfor f in *.tvg.json; do\n\tn=\"$${f%.tvg.json}\"\n" +
					"\tterravision draw --source \"$$f\" --annotate \"$$n.annotation.json\" --format svg --outfile \"/work/out/$$n\"\ndone"},
				"image": testImage, "network_mode": "none", "cap_drop": []any{"ALL"}, "security_opt": []any{"no-new-privileges:true"},
				"pids_limit": pidsLimit, "environment": map[string]any{"SOURCE_DATE_EPOCH": "1798412718"},
			}, s)
		})
		t.Run("project の名前は、場所ごとに違う", func(t *testing.T) {
			t.Parallel()
			a, b := t.TempDir(), t.TempDir()
			require.NoError(t, writeCompose(a, testImage, "1"))
			require.NoError(t, writeCompose(b, testImage, "1"))
			assert.NotEqual(t, readCompose(t, a).Name, readCompose(t, b).Name)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("書く場所が無ければ落ちる", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, writeCompose(filepath.Join(t.TempDir(), "none"), testImage, "1"), os.ErrNotExist)
		})
	})
}

func Test_drawInContainer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("材料を標準入力で渡し、順に進めてコンテナを消す", func(t *testing.T) {
			t.Parallel()
			dir, f := t.TempDir(), goodTool()
			d := deps{log: io.Discard, tool: f.command, environ: []string{"COMPOSE_FILE=x", "HOME=/h"}}
			require.NoError(t, drawInContainer(t.Context(), d, dir, []byte("材料")))
			assert.Equal(t, []string{stepCreate, stepCopyIn, stepUp, stepCopyOut, stepDown}, f.steps)
			assert.Equal(t, []string{"HOME=/h"}, f.envs[stepUp])
			got, err := os.ReadFile(filepath.Join(dir, "in.tar"))
			require.NoError(t, err)
			assert.Equal(t, "材料", string(got))
			assert.FileExists(t, filepath.Join(dir, "out/a.dot.svg"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name, step string
			want       error
		}{
			{"コンテナを作れない", stepCreate, errDocker},
			{"材料を写せない", stepCopyIn, errDocker},
			{"描く道具が落ちる", stepUp, errDraw},
			{"画像を取り出せない", stepCopyOut, errDocker},
			{"コンテナを消せない", stepDown, errDocker},
		} {
			t.Run(c.name+"なら落ち、先へ進まずにコンテナを消す", func(t *testing.T) {
				t.Parallel()
				f := goodTool()
				f.scripts[c.step] = "cat > /dev/null; exit 1"
				err := drawInContainer(t.Context(), deps{log: io.Discard, tool: f.command}, t.TempDir(), nil)
				require.ErrorIs(t, err, c.want)
				all := []string{stepCreate, stepCopyIn, stepUp, stepCopyOut, stepDown}
				want := all[:slices.Index(all, c.step)+1]
				if c.step != stepDown {
					want = append(slices.Clone(want), stepDown)
				}
				assert.Equal(t, want, f.steps)
			})
		}
		t.Run("描けず、コンテナも消せなければ、どちらの誤りも返す", func(t *testing.T) {
			t.Parallel()
			f := goodTool()
			f.scripts[stepUp], f.scripts[stepDown] = "exit 1", "exit 1"
			err := drawInContainer(t.Context(), deps{log: io.Discard, tool: f.command}, t.TempDir(), nil)
			require.ErrorIs(t, err, errDraw)
			require.ErrorIs(t, err, errDocker)
		})
		t.Run("画像を置く場所を作れなければ、描き始めない", func(t *testing.T) {
			t.Parallel()
			dir, f := t.TempDir(), goodTool()
			put(t, dir, "out", "")
			require.ErrorIs(t, drawInContainer(t.Context(), deps{log: io.Discard, tool: f.command}, dir, nil), errDocker)
			assert.Equal(t, []string{stepDown}, f.steps)
		})
		t.Run("描く途中で中断されても、コンテナを消す", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			dir, f := t.TempDir(), goodTool()
			f.cancel = cancel
			f.scripts[stepDown] = "echo done > down"
			require.ErrorIs(t, drawInContainer(ctx, deps{log: io.Discard, tool: f.command}, dir, nil), errDocker)
			assert.FileExists(t, filepath.Join(dir, "down"))
		})
	})
}

func Test_readImages(t *testing.T) {
	t.Parallel()
	const svg = `<svg><g class="edge"></g></svg>`

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("名前とちょうど一致すれば、中身を返す", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			put(t, dir, "a.dot.svg", svg)
			got, err := readImages(dir, map[string]int{"a": 1})
			require.NoError(t, err)
			assert.Equal(t, map[string]string{"a": svg}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for name, files := range map[string]map[string]string{
			"1枚も無い":         nil,
			"1枚足りない":        {"a.dot.svg": svg},
			"材料に無い画像が在る":    {"a.dot.svg": svg, "b.dot.svg": svg, "c.dot.svg": svg},
			"画像でないファイルが在る":  {"a.dot.svg": svg, "b.dot.svg": svg, "a.txt": ""},
			"画像の名前のディレクトリ":  {"a.dot.svg": svg, "b.dot.svg/x": svg},
			"SVG でない":       {"a.dot.svg": svg, "b.dot.svg": "x"},
			"途中で切れている":      {"a.dot.svg": svg, "b.dot.svg": `<svg><g class="edge"></g>`},
			"閉じるタグだけが在る":    {"a.dot.svg": svg, "b.dot.svg": `<g class="edge"></g></svg>`},
			"線が描かれていない":     {"a.dot.svg": svg, "b.dot.svg": "<svg></svg>"},
			"線がコメントの中にだけ在る": {"a.dot.svg": svg, "b.dot.svg": `<svg><!-- class="edge" --></svg>`},
			"線が多い":          {"a.dot.svg": svg, "b.dot.svg": `<svg><g class="edge"></g><g class="edge"></g></svg>`},
		} {
			t.Run(name+"なら落ちる", func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				for n, body := range files {
					put(t, dir, n, body)
				}
				_, err := readImages(dir, map[string]int{"a": 1, "b": 1})
				require.ErrorIs(t, err, errDraw)
			})
		}
		t.Run("取り出した場所が無ければ落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := readImages(filepath.Join(t.TempDir(), "none"), map[string]int{"a": 1})
			require.ErrorIs(t, err, errDraw)
		})
	})
}

func Test_countEdges(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("線の要素だけを数え、コメントと文字とほかの class は数えない", func(t *testing.T) {
			t.Parallel()
			n, err := countEdges([]byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"><!-- <g class="edge"/> --><g class="node"/><g id="edge"/><g xmlns:m="urn:m" m:class="edge"/><g class="edge"><g class="edge"/></g>class="edge"</svg>`))
			require.NoError(t, err)
			assert.Equal(t, 2, n)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for name, body := range map[string]string{"空": "", "文字だけ": "x", "閉じていない": "<svg><g>", "最上位が svg でない": "<html><svg/></html>", "svg の外に線が在る": `<svg/><g class="edge"/>`, "svg が2つ在る": "<svg/><svg/>"} {
			t.Run(name+"なら落ちる", func(t *testing.T) {
				t.Parallel()
				_, err := countEdges([]byte(body))
				require.Error(t, err)
			})
		}
	})
}

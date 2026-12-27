package markers_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/markers"
)

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した名前空間の印だけを数える", func(t *testing.T) {
			t.Parallel()
			n, err := markers.New("sample").Count("# sample:line\n# other:line\n")
			require.NoError(t, err)
			assert.Equal(t, 1, n)
		})

		// 名前空間を正規表現として読むと、`.` が任意の1文字に当たり別の名前空間の印を拾う。
		t.Run("名前空間の記号を文字どおりに読む", func(t *testing.T) {
			t.Parallel()
			n, err := markers.New("a.b").Count("# axb:line\n")
			require.NoError(t, err)
			assert.Equal(t, 0, n)
		})
	})
}

func TestMarkers_Count(t *testing.T) {
	t.Parallel()
	m := markers.New("sample")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("3つのコメント記法の印を数える", func(t *testing.T) {
			t.Parallel()
			n, err := m.Count("// sample:begin\n# sample:end\n<!-- sample:line -->\n")
			require.NoError(t, err)
			assert.Equal(t, 3, n)
		})

		t.Run("名前空間を含まない行は数えない", func(t *testing.T) {
			t.Parallel()
			n, err := m.Count("a\n# 普通のコメント\n")
			require.NoError(t, err)
			assert.Equal(t, 0, n)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		// コメントの外に置いた印は取り除かれないので、綴りの揺れとして落とす。
		t.Run("コメントの外の印はエラーにする", func(t *testing.T) {
			t.Parallel()
			_, err := m.Count("sample:line\n")
			require.ErrorIs(t, err, markers.ErrUnknownMarker)
		})

		t.Run("解釈できない印はエラーにして0を返す", func(t *testing.T) {
			t.Parallel()
			n, err := m.Count("ok\n# sample:lines\n")
			assert.Zero(t, n)
			require.ErrorIs(t, err, markers.ErrUnknownMarker)
			assert.Contains(t, err.Error(), "2 行目")
		})
	})
}

func TestMarkers_Strip(t *testing.T) {
	t.Parallel()
	m := markers.New("sample")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name string
			in   string
			want string
		}{
			{
				name: "begin から end までを印の行ごと消す",
				in:   "a\n# sample:begin\nb\n# sample:end\nc\n",
				want: "a\nc\n",
			},
			{
				name: "入れ子の begin を深さで数える",
				in:   "a\n# sample:begin\n# sample:begin\nb\n# sample:end\nc\n# sample:end\nd\n",
				want: "a\nd\n",
			},
			{
				name: "line の印がある行を消す",
				in:   "a\nb <!-- sample:line -->\nc\n",
				want: "a\nc\n",
			},
			{
				name: "replace-with の後ろの行を字下げを残して戻す",
				in:   "a\n  # sample:replace-begin\n  old: 1\n  # sample:replace-with\n  # = new: 2\n  # sample:replace-end\nb\n",
				want: "a\n  new: 2\nb\n",
			},
			{
				name: "Markdown の replace-with の行を戻す",
				in:   "<!-- sample:replace-begin -->\n古い\n<!-- sample:replace-with -->\n<!-- = 新しい -->\n<!-- sample:replace-end -->\n",
				want: "新しい\n",
			},
			{
				name: "replace-with の無い replace は区間を消すだけにする",
				in:   "a\n// sample:replace-begin\nb\n// sample:replace-end\nc",
				want: "a\nc",
			},
			{
				name: "begin の中の replace は戻さずに消す",
				in:   "a\n# sample:begin\n# sample:replace-begin\n# sample:replace-with\n# = x\n# sample:replace-end\n# sample:end\nb",
				want: "a\nb",
			},
			{
				name: "取り除いた跡に並ぶ空行を1つにする",
				in:   "a\n\n# sample:begin\nb\n# sample:end\n\nc",
				want: "a\n\nc",
			},
			{
				name: "取り除いていない場所の連続した空行は残す",
				in:   "a\n\n\nb\n# sample:line\nc",
				want: "a\n\n\nb\nc",
			},
			{
				name: "CRLF のファイルの行末を保つ",
				in:   "a\r\n<!-- sample:replace-begin -->\r\nb\r\n<!-- sample:replace-with -->\r\n<!-- = c -->\r\n<!-- sample:replace-end -->\r\n",
				want: "a\r\nc\r\n",
			},
			{
				name: "空の内容は空のまま返す",
				in:   "",
				want: "",
			},
			{
				name: "印が無ければ内容を変えない",
				in:   "a\nb\n",
				want: "a\nb\n",
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				got, err := m.Strip(tt.in)
				require.NoError(t, err)
				assert.Equal(t, tt.want, got)
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name    string
			in      string
			wantErr error
			wantMsg string
		}{
			{name: "閉じていない begin はエラーにする", in: "a\n# sample:begin\nb", wantErr: markers.ErrUnbalanced, wantMsg: "2 行目"},
			{name: "begin の無い end はエラーにする", in: "# sample:end", wantErr: markers.ErrUnbalanced, wantMsg: "1 行目"},
			{name: "replace-begin の無い replace-with はエラーにする", in: "# sample:replace-with", wantErr: markers.ErrUnbalanced},
			{name: "replace-begin の無い replace-end はエラーにする", in: "# sample:replace-end", wantErr: markers.ErrUnbalanced},
			{name: "閉じていない replace-begin はエラーにする", in: "# sample:replace-begin\na", wantErr: markers.ErrUnbalanced, wantMsg: "1 行目"},
			{name: "入れ子の replace-begin はエラーにする", in: "# sample:replace-begin\n# sample:replace-begin", wantErr: markers.ErrNestedReplace},
			{name: "replace-with が2回あればエラーにする", in: "# sample:replace-begin\n# sample:replace-with\n# sample:replace-with", wantErr: markers.ErrUnbalanced},
			{name: "replace の区間の中の begin はエラーにする", in: "# sample:replace-begin\n# sample:begin", wantErr: markers.ErrUnbalanced},
			{name: "begin の中の = の形でない戻す行もエラーにする", in: "# sample:begin\n# sample:replace-begin\n# sample:replace-with\nraw\n# sample:replace-end\n# sample:end", wantErr: markers.ErrBadReplacement},
			{name: "replace の区間の中の line はエラーにする", in: "# sample:replace-begin\n# sample:line", wantErr: markers.ErrUnbalanced},
			{name: "= の形でない戻す行はエラーにする", in: "# sample:replace-begin\n# sample:replace-with\nraw\n# sample:replace-end", wantErr: markers.ErrBadReplacement, wantMsg: "3 行目"},
			{name: "解釈できない印はエラーにする", in: "# sample:bgin", wantErr: markers.ErrUnknownMarker},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				got, err := m.Strip(tt.in)
				require.ErrorIs(t, err, tt.wantErr)
				assert.Empty(t, got)
				if tt.wantMsg != "" {
					assert.Contains(t, err.Error(), tt.wantMsg)
				}
			})
		}
	})
}

func TestMarkers_Layout(t *testing.T) {
	t.Parallel()
	m := markers.New("sample")

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("begin と end の間と印の行を区間とし、印の行番号を返す", func(t *testing.T) {
			t.Parallel()
			l, err := m.Layout("a\n# sample:begin\nb\n# sample:end\nc")
			require.NoError(t, err)
			assert.Equal(t, []bool{false, false, true, true, true, false}, l.InRegion)
			assert.Equal(t, []int{2, 4}, l.Marks)
		})

		t.Run("line の印はその行だけを区間とする", func(t *testing.T) {
			t.Parallel()
			l, err := m.Layout("a\nb # sample:line\nc")
			require.NoError(t, err)
			assert.Equal(t, []bool{false, false, true, false}, l.InRegion)
			assert.Equal(t, []int{2}, l.Marks)
		})

		t.Run("replace の区間は replace-with の後ろの行も区間とする", func(t *testing.T) {
			t.Parallel()
			l, err := m.Layout("# sample:replace-begin\na\n# sample:replace-with\n# = b\n# sample:replace-end\nc")
			require.NoError(t, err)
			assert.Equal(t, []bool{false, true, true, true, true, true, false}, l.InRegion)
			assert.Equal(t, []int{1, 3, 5}, l.Marks)
		})

		t.Run("入れ子の区間は外側の end まで区間とする", func(t *testing.T) {
			t.Parallel()
			l, err := m.Layout("# sample:begin\n# sample:begin\n# sample:end\na\n# sample:end\nb")
			require.NoError(t, err)
			assert.Equal(t, []bool{false, true, true, true, true, true, false}, l.InRegion)
		})

		t.Run("CRLF の行も印として読む", func(t *testing.T) {
			t.Parallel()
			l, err := m.Layout("a\r\n# sample:line\r\nb")
			require.NoError(t, err)
			assert.Equal(t, []int{2}, l.Marks)
		})

		t.Run("印の無い内容では区間も印も無い", func(t *testing.T) {
			t.Parallel()
			l, err := m.Layout("a\nb")
			require.NoError(t, err)
			assert.Equal(t, []bool{false, false, false}, l.InRegion)
			assert.Empty(t, l.Marks)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対応の取れない印は ErrUnbalanced", func(t *testing.T) {
			t.Parallel()
			_, err := m.Layout("# sample:begin\na")
			require.ErrorIs(t, err, markers.ErrUnbalanced)
		})

		t.Run("綴りの揺れた印は ErrUnknownMarker", func(t *testing.T) {
			t.Parallel()
			_, err := m.Layout("# Sample:line")
			require.ErrorIs(t, err, markers.ErrUnknownMarker)
		})
	})
}

func TestMarkers_Keep(t *testing.T) {
	t.Parallel()
	m := markers.New("ns")

	for name, c := range map[string]struct{ in, want string }{
		"区間の中身を残し、印の行を外す":             {"a\n# ns:begin\nb\n# ns:begin\nc\n# ns:end\n# ns:end\nd\n", "a\nb\nc\nd\n"},
		"line の印を、前の空白と一緒に外す":         {"a  # ns:line\nb // ns:line 理由\nc <!-- ns:line --> d\n", "a\nb\nc d\n"},
		"印だけの行は落とす":                   {"a\n  # ns:line\nb\n", "a\nb\n"},
		"replace は前を残し、戻す行を捨てる":       {"<!-- ns:replace-begin -->\nold\n<!-- ns:replace-with -->\n<!-- = new -->\n<!-- ns:replace-end -->\nz\n", "old\nz\n"},
		"中身が空の replace の跡に、空行を2つ並べない": {"a\n\n# ns:replace-begin\n# ns:replace-with\n# = x\n# ns:replace-end\n\nb\n", "a\n\nb\n"},
		"別の名前空間の印は残す":                 {"# ns:begin\na # other:line\n# ns:end\nb <!-- ns:line --> <!-- other:line -->\n", "a # other:line\nb <!-- other:line -->\n"},
		"区間の中の空行を残す":                  {"# ns:begin\na\n\nb\n# ns:end\n", "a\n\nb\n"},
		"CRLF を保つ":                    {"a # ns:line\r\n# ns:begin\r\nb\r\n# ns:end\r\n", "a\r\nb\r\n"},
		"印が無ければ変えない":                  {"a\n\n\nb\n", "a\n\n\nb\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := m.Keep(c.in)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	for name, c := range map[string]struct {
		in   string
		want error
	}{
		"閉じない区間":               {"# ns:begin\na\n", markers.ErrUnbalanced},
		"知らない語":                {"# ns:lines\n", markers.ErrUnknownMarker},
		"戻す行の形の誤り":             {"# ns:replace-begin\na\n# ns:replace-with\nb\n# ns:replace-end\n", markers.ErrBadReplacement},
		"同じコメントに別の印が続く":        {"a # ns:line # other:line\n", markers.ErrUnknownMarker},
		"replace の区間の中の begin": {"# ns:replace-begin\na # ns:begin\n# ns:replace-end\n", markers.ErrUnbalanced},
	} {
		t.Run(name+"はエラーにする", func(t *testing.T) {
			t.Parallel()
			got, err := m.Keep(c.in)
			require.ErrorIs(t, err, c.want)
			assert.Empty(t, got)
		})
	}
}

func TestCrossing(t *testing.T) {
	t.Parallel()

	for name, in := range map[string]string{
		"離れた区間":        "# a:begin\n# a:end\n# b:begin\n# b:end\n",
		"入れ子":          "# a:begin\n# b:begin\n# b:end\n# a:end\n",
		"replace の入れ子": "# a:begin\n# b:replace-begin\nx\n# b:replace-end\n# a:end\n",
		"区間の中の line":   "# a:begin\nx # b:line\n# a:end\n",
		"印が無い":         "x\n",
	} {
		t.Run(name+"は通す", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, markers.Crossing(in, []string{"a", "b"}))
			require.NoError(t, markers.Crossing(in, []string{"b", "a"}))
		})
	}

	t.Run("交差は、名前空間の順によらず位置を添えて拒む", func(t *testing.T) {
		t.Parallel()
		in := "# a:begin\n# b:begin\n# a:end\n# b:replace-begin\n# b:replace-end\n# b:end\n"
		for _, nss := range [][]string{{"a", "b"}, {"b", "a"}, {"c", "b", "a"}} {
			err := markers.Crossing(in, nss)
			require.ErrorIs(t, err, markers.ErrCrossing)
			assert.Contains(t, err.Error(), "a の 1-3 行目と b の 2-6 行目")
		}
	})

	t.Run("1つの行に2つの名前空間の印があれば拒む", func(t *testing.T) {
		t.Parallel()
		in := "<!-- a:begin --> <!-- b:line -->\nx\n<!-- a:end -->\n"
		require.ErrorIs(t, markers.Crossing(in, []string{"a", "b"}), markers.ErrCrossing)
	})

	t.Run("入れ子の内側の区間の交差も拒む", func(t *testing.T) {
		t.Parallel()
		in := "# a:begin\n# a:begin\n# b:begin\n# a:end\n# b:end\n# a:end\n"
		require.ErrorIs(t, markers.Crossing(in, []string{"a", "b"}), markers.ErrCrossing)
	})

	t.Run("印を解釈できなければ、その理由で拒む", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, markers.Crossing("# b:begin\n", []string{"a", "b"}), markers.ErrUnbalanced)
	})
}

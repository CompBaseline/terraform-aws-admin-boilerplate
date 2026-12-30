package main

import (
	"bytes"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// dtDigits は、12桁続く数字を含む ID。伏せる処理を通すと壊れる。
	dtTokyo    = "0a1b2c3d4e5f60718293a4b5c6d7e8f9"
	dtDigits   = "fedc123456789012fedcba9876fedcba"
	dtOther    = "00000000000000000000000000abcdef"
	dtSecurity = "222222222222"
	dtList     = "guardduty list-detectors"
	dtRootTF   = `locals {
	audit_evidence_writers = {
		guardduty = {
			account_id = local.account_ids["security"]
			detectors = {
				"ap-northeast-1" = "` + dtTokyo + `"
				"us-east-1"      = "` + dtDigits + `"
			}
		}
	}
}
` + dtModuleTF
	dtNoWriterTF = "locals {\naudit_evidence_writers = {}\n}\n" + dtModuleTF
	dtModuleTF   = "module \"audit_evidence\" {\nwriters = local.audit_evidence_writers\n}\n"
)

var dtRootPath = path.Join(testUsecase, envRootsFromSectool, auditEnv, auditRootFile)

func dtGet(id string) string { return "guardduty get-detector --detector-id " + id }

func dtFiles(root string) map[string]string {
	files := gdFiles()
	files[dtRootPath] = root

	return files
}

// dtWorld は、security の資格情報で、使うリージョン（ap-northeast-1・us-east-1 の順に読む）の detector が ids と statuses の世界。
func dtWorld(t *testing.T, ids, statuses [2]string) *fakeAWS {
	t.Helper()

	f := newFakeAWS(t, map[string]awsResult{
		callerIdentity: callerOf(dtSecurity),
		describeOrg:    ok(`{"Organization":{"Id":"o-1","MasterAccountId":"111111111111"}}`),
		gdAccountIDs:   gdIDs(gdIDsJSON),
		imsAccountInfo: ok(`{"AccountName":"tabp-security","AccountState":"ACTIVE"}`),
		dtGet(ids[0]):  ok(gdmDetector(statuses[0], nil, nil)),
		dtGet(ids[1]):  ok(gdmDetector(statuses[1], nil, nil)),
	})
	f.seq = map[string][]awsResult{dtList: {ok(`{"DetectorIds":["` + ids[0] + `"]}`), ok(`{"DetectorIds":["` + ids[1] + `"]}`)}}

	return f
}

func dtGood(t *testing.T) *fakeAWS {
	t.Helper()

	return dtWorld(t, [2]string{dtTokyo, dtDigits}, [2]string{"ENABLED", "ENABLED"})
}

// dtRun は、伏せる書き手を通した出力を返す。
func dtRun(t *testing.T, f *fakeAWS, files map[string]string) (string, error) {
	t.Helper()

	o := testOptionsUC(files)

	org, err := readOrganization(o.readFile, testUsecase, testProject)
	require.NoError(t, err)

	var out bytes.Buffer

	err = showDetectors(o, testClient(f), &maskWriter{w: &out, mask: true}, org)

	return out.String(), err
}

func Test_declaredDetectors(t *testing.T) {
	t.Parallel()

	t.Run("リージョンごとの ID を読む", func(t *testing.T) {
		t.Parallel()

		got, err := declaredDetectors(testOptionsUC(dtFiles(dtRootTF)))
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"ap-northeast-1": dtTokyo, "us-east-1": dtDigits}, got)
	})

	t.Run("書き手に guardduty が無ければ nil", func(t *testing.T) {
		t.Parallel()

		got, err := declaredDetectors(testOptionsUC(dtFiles(dtNoWriterTF)))
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	for name, root := range map[string]string{
		"ID が字面でない":         strings.Replace(dtRootTF, `"`+dtTokyo+`"`, "var.id", 1),
		"writers が別の値":      strings.Replace(dtRootTF, "= local.audit_evidence_writers", "= local.other", 1),
		"module が無い":        strings.Replace(dtRootTF, dtModuleTF, "", 1),
		"ID が空":             strings.Replace(dtRootTF, dtTokyo, "", 1),
		"書き手が security でない": strings.Replace(dtRootTF, `["security"]`, `["dev"]`, 1),
		"リージョンが重なる":         strings.Replace(dtRootTF, `"us-east-1"     `, `"ap-northeast-1"`, 1),
	} {
		t.Run(name+"なら errDeclShape", func(t *testing.T) {
			t.Parallel()

			_, err := declaredDetectors(testOptionsUC(dtFiles(root)))
			require.ErrorIs(t, err, errDeclShape)
		})
	}

	t.Run("log-archive の root が読めなければ errHCL", func(t *testing.T) {
		t.Parallel()

		_, err := declaredDetectors(testOptionsUC(gdFiles()))
		require.ErrorIs(t, err, errHCL)
	})
}

func Test_readDetectorIDs(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, f *fakeAWS) (map[string]string, error) {
		t.Helper()

		return readDetectorIDs(testClient(f), newReport(&bytes.Buffer{}, "t"), gdRegions, "ENABLED")
	}

	t.Run("どのリージョンも満たせば、リージョンごとの ID", func(t *testing.T) {
		t.Parallel()

		got, err := run(t, dtGood(t))
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"ap-northeast-1": dtTokyo, "us-east-1": dtDigits}, got)
	})

	t.Run("1つのリージョンでも欠ければ nil", func(t *testing.T) {
		t.Parallel()

		got, err := run(t, dtWorld(t, [2]string{dtTokyo, dtDigits}, [2]string{"ENABLED", "DISABLED"}))
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("読めない応答は errAWSResponse", func(t *testing.T) {
		t.Parallel()

		_, err := run(t, newFakeAWS(t, map[string]awsResult{dtList: ok(`{}`)}))
		require.ErrorIs(t, err, errAWSResponse)
	})
}

func Test_showDetectors(t *testing.T) {
	t.Parallel()

	t.Run("宣言の ID と同じなら、12桁続く数字を含む ID も壊さずに出して通る", func(t *testing.T) {
		t.Parallel()

		f := dtGood(t)
		out, err := dtRun(t, f, dtFiles(dtRootTF))
		require.NoError(t, err)
		assert.Equal(t, gdRegions, calledRegions(f, dtList))
		assert.Equal(t, gdRegions, calledRegions(f, "guardduty get-detector"))
		assert.Contains(t, out, `  "ap-northeast-1" = "`+dtTokyo+`"`+"\n")
		assert.Contains(t, out, `  "us-east-1" = "`+dtDigits+`"`+"\n")
		assert.NotContains(t, out, dtSecurity)
	})

	t.Run("宣言に guardduty が無ければ、ID を出し、照らしていないと言う", func(t *testing.T) {
		t.Parallel()

		out, err := dtRun(t, dtGood(t), dtFiles(dtNoWriterTF))
		require.NoError(t, err)
		assert.Contains(t, out, dtTokyo)
		assert.Contains(t, out, "照らしていません")
	})

	t.Run("宣言の ID とだけ違えば、実物の ID を出して errNG", func(t *testing.T) {
		t.Parallel()

		out, err := dtRun(t, dtGood(t), dtFiles(strings.Replace(dtRootTF, dtTokyo, dtOther, 1)))
		require.ErrorIs(t, err, errNG)
		assert.Contains(t, out, dtTokyo)
		assert.Contains(t, out, dtDigits)
		assert.NotContains(t, out, dtOther)
		assert.Contains(t, out, "❌ ap-northeast-1 の detector の ID が")
	})

	// 有効にする宣言では、止まっている detector を受けない。sample の印を取り除いた木では、宣言の切り替えが無く、常にこの形になる。
	for name, f := range map[string]func(*testing.T) *fakeAWS{
		"止まっている detector が在る": func(t *testing.T) *fakeAWS {
			return dtWorld(t, [2]string{dtTokyo, dtDigits}, [2]string{"ENABLED", "DISABLED"})
		},
		"どちらも止まっている": func(t *testing.T) *fakeAWS {
			return dtWorld(t, [2]string{dtTokyo, dtDigits}, [2]string{"DISABLED", "DISABLED"})
		},
		"ID が大文字を含む32桁": func(t *testing.T) *fakeAWS {
			return dtWorld(t, [2]string{dtTokyo, "ABC" + dtOther[3:]}, [2]string{"ENABLED", "ENABLED"})
		},
		"ID が31桁": func(t *testing.T) *fakeAWS {
			return dtWorld(t, [2]string{dtTokyo, dtOther[1:]}, [2]string{"ENABLED", "ENABLED"})
		},
		"ID が33桁": func(t *testing.T) *fakeAWS {
			return dtWorld(t, [2]string{dtTokyo, dtOther + "0"}, [2]string{"ENABLED", "ENABLED"})
		},
		"状態が知らない値": func(t *testing.T) *fakeAWS {
			return dtWorld(t, [2]string{dtTokyo, dtDigits}, [2]string{"ENABLED", dtTokyo})
		},
		"detector の無いリージョンが在る": func(t *testing.T) *fakeAWS {
			f := dtGood(t)
			f.seq[dtList][1] = ok(`{"DetectorIds":[]}`)

			return f
		},
		"detector が2つのリージョンが在る": func(t *testing.T) *fakeAWS {
			f := dtGood(t)
			f.seq[dtList][1] = ok(`{"DetectorIds":["` + dtDigits + `","` + dtOther + `"]}`)

			return f
		},
	} {
		for kind, root := range map[string]string{
			"宣言の ID と同じ":        dtRootTF,
			"宣言の ID とも違う":       strings.Replace(dtRootTF, dtTokyo, dtOther, 1),
			"宣言に guardduty が無い": dtNoWriterTF,
		} {
			t.Run(name+"なら、"+kind+"ときも、どのリージョンの ID も出さず errNG", func(t *testing.T) {
				t.Parallel()

				out, err := dtRun(t, f(t), dtFiles(root))
				require.ErrorIs(t, err, errNG)

				for _, id := range []string{dtTokyo, dtDigits, dtOther[3:31], " = \""} {
					assert.NotContains(t, out, id)
				}

				assert.Contains(t, out, "ID を出しません")
			})
		}
	}

	t.Run("対応表の ID が同じでも、アカウントの名前が security のものでなければ、detector を読まずに errPrecondition", func(t *testing.T) {
		t.Parallel()

		f := dtGood(t)
		f.seq = nil
		f.responses[imsAccountInfo] = ok(`{"AccountName":"tabp-prd","AccountState":"ACTIVE"}`)

		_, err := dtRun(t, f, dtFiles(dtRootTF))
		require.ErrorIs(t, err, errPrecondition)
		assert.NotContains(t, f.joined(), dtList)
	})

	t.Run("2つ目のリージョンを読めなければ、1つ目の ID も出さずに errAWSResponse", func(t *testing.T) {
		t.Parallel()

		f := dtGood(t)
		f.seq[dtList][1] = ok(`{}`)

		out, err := dtRun(t, f, dtFiles(dtRootTF))
		require.ErrorIs(t, err, errAWSResponse)
		assert.NotContains(t, out, dtTokyo)
	})

	t.Run("資格情報が対応表の security でなければ、detector を読まずに errPrecondition", func(t *testing.T) {
		t.Parallel()

		f := dtGood(t)
		f.seq = nil
		f.responses[callerIdentity] = callerOf("333333333333")

		out, err := dtRun(t, f, dtFiles(dtRootTF))
		require.ErrorIs(t, err, errPrecondition)
		assert.Empty(t, out)
		assert.NotContains(t, f.joined(), dtList)
	})

	t.Run("宣言のリージョンが使うリージョンと違えば、detector を読まずに errDeclShape", func(t *testing.T) {
		t.Parallel()

		f := dtGood(t)
		f.seq = nil

		_, err := dtRun(t, f, dtFiles(strings.Replace(dtRootTF, `"us-east-1" `, `"eu-west-1" `, 1)))
		require.ErrorIs(t, err, errDeclShape)
		assert.NotContains(t, f.joined(), dtList)
	})

	// sample:begin
	stopped := func(root string) map[string]string {
		files := gdStoppedFiles("\tguardduty_on = false\n")
		files[dtRootPath] = root

		return files
	}

	t.Run("止める宣言では、DISABLED の detector の ID を出して通る", func(t *testing.T) {
		t.Parallel()

		out, err := dtRun(t, dtWorld(t, [2]string{dtTokyo, dtDigits}, [2]string{"DISABLED", "DISABLED"}), stopped(dtRootTF))
		require.NoError(t, err)
		assert.Contains(t, out, dtTokyo)
	})

	t.Run("止める宣言では、ENABLED の detector を受けない", func(t *testing.T) {
		t.Parallel()

		out, err := dtRun(t, dtWorld(t, [2]string{dtTokyo, dtDigits}, [2]string{"DISABLED", "ENABLED"}), stopped(dtRootTF))
		require.ErrorIs(t, err, errNG)
		assert.NotContains(t, out, dtTokyo)
	})
	// sample:end
}

func Test_publicDetectorStatus(t *testing.T) {
	t.Parallel()

	t.Run("文書にある状態だけをそのまま返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "ENABLED", publicDetectorStatus("ENABLED"))
		assert.Equal(t, "DISABLED", publicDetectorStatus("DISABLED"))
		assert.Equal(t, "ほかの値", publicDetectorStatus(dtTokyo))
	})
}

func Test_writeUnmasked(t *testing.T) {
	t.Parallel()

	t.Run("伏せる書き手でも、そのまま書く", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		require.NoError(t, writeUnmasked(&maskWriter{w: &out, mask: true}, dtDigits))
		assert.Equal(t, dtDigits, out.String())
	})

	t.Run("書けなければ誤りを返す", func(t *testing.T) {
		t.Parallel()
		require.Error(t, writeUnmasked(&maskWriter{w: failingWriter{}, mask: true}, "a"))
	})

	t.Run("ほかの書き手にも書く", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		require.NoError(t, writeUnmasked(&out, "a"))
		assert.Equal(t, "a", out.String())
	})
}

func Test_guardDutyWriterObject(t *testing.T) {
	t.Parallel()

	t.Run("guardduty の object の式を返し、無ければ nil", func(t *testing.T) {
		t.Parallel()

		got, err := guardDutyWriterObject(parseHCL(t, dtRootTF))
		require.NoError(t, err)
		assert.Len(t, got.Items, 2)

		none, err := guardDutyWriterObject(parseHCL(t, dtNoWriterTF))
		require.NoError(t, err)
		assert.Nil(t, none)
	})

	for name, src := range map[string]string{
		"書き手が object でない":        "locals {\naudit_evidence_writers = local.x\n}\n",
		"guardduty が object でない": "locals {\naudit_evidence_writers = { guardduty = null }\n}\n",
		"guardduty が2つ":          "locals {\naudit_evidence_writers = { guardduty = {}, \"guardduty\" = {} }\n}\n",
		"local が無い":              "locals {}\n",
	} {
		t.Run(name+"なら errDeclShape", func(t *testing.T) {
			t.Parallel()

			_, err := guardDutyWriterObject(parseHCL(t, src))
			require.ErrorIs(t, err, errDeclShape)
		})
	}
}

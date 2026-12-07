package mage

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pgDumpSample reads the real `pg_dump --schema-only --no-owner
// --no-privileges` output of PostgreSQL 18.7 from testdata/pg_dump.
func pgDumpSample(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "pg_dump", "schema_only.sql"))
	require.NoError(t, err)
	return string(data)
}

func TestNormalizeSchemaDumpKeepsOnlyStatements(t *testing.T) {
	assert.Equal(t, []string{
		"CREATE TABLE public.schema_migrations (",
		"    version text NOT NULL",
		");",
		"CREATE TABLE public.widgets (",
		"    id bigint NOT NULL,",
		"    name text NOT NULL",
		");",
		"ALTER TABLE ONLY public.schema_migrations",
		"    ADD CONSTRAINT schema_migrations_pkey PRIMARY KEY (version);",
		"ALTER TABLE ONLY public.widgets",
		"    ADD CONSTRAINT widgets_pkey PRIMARY KEY (id);",
		"CREATE INDEX widgets_name_idx ON public.widgets USING btree (name);",
	}, normalizeSchemaDump(pgDumpSample(t)))
}

func TestNormalizeSchemaDumpIgnoresRandomRestrictKeysAndLineEndings(t *testing.T) {
	sample := pgDumpSample(t)
	other := strings.ReplaceAll(sample, "X2OWEscEeD20Sw4jXORT02UzMQOKKHKXsY7SU2lIKbRY10c5pgu6oM8SigEnGQr", "AnotherRandomKey")
	other = strings.ReplaceAll(other, "\n", "  \r\n")
	assert.Equal(t, normalizeSchemaDump(sample), normalizeSchemaDump(other))
}

func TestUnifiedDiff(t *testing.T) {
	a := normalizeSchemaDump(pgDumpSample(t))
	assert.Empty(t, unifiedDiff(a, a, "fresh", "upgrade"), "equal schemas have no diff")

	b := append([]string{}, a...)
	b[5] = "    name text NOT NULL,"
	b = append(b[:6], append([]string{"    size integer"}, b[6:]...)...)
	assert.Equal(t, "--- fresh\n+++ upgrade\n@@ -3,7 +3,8 @@\n );\n CREATE TABLE public.widgets (\n     id bigint NOT NULL,\n"+
		"-    name text NOT NULL\n+    name text NOT NULL,\n+    size integer\n );\n ALTER TABLE ONLY public.schema_migrations\n"+
		"     ADD CONSTRAINT schema_migrations_pkey PRIMARY KEY (version);\n", unifiedDiff(a, b, "fresh", "upgrade"))
}

func TestUnifiedDiffSplitsDistantChangesIntoHunks(t *testing.T) {
	a := make([]string, 30)
	for i := range a {
		a[i] = "line " + strconv.Itoa(i)
	}
	b := append([]string{}, a...)
	b[2], b[25] = "changed 2", "changed 25"

	diff := unifiedDiff(a, b, "a", "b")
	assert.Equal(t, 2, strings.Count(diff, "\n@@ "))
	assert.Contains(t, diff, "@@ -1,6 +1,6 @@\n line 0\n line 1\n-line 2\n+changed 2\n line 3\n")
	assert.Contains(t, diff, "@@ -23,7 +23,7 @@\n line 22\n")
	assert.NotContains(t, diff, "line 12", "lines far from a change are not shown")
}

func TestUnifiedDiffHandlesInsertionsAtTheEdgesAndCapsOutput(t *testing.T) {
	assert.Equal(t, "--- a\n+++ b\n@@ -1,0 +1,1 @@\n+new\n", unifiedDiff(nil, []string{"new"}, "a", "b"))
	assert.Equal(t, "--- a\n+++ b\n@@ -1,1 +1,0 @@\n-old\n", unifiedDiff([]string{"old"}, nil, "a", "b"))

	many := make([]string, maxSchemaDiffLines+50)
	for i := range many {
		many[i] = "statement " + strconv.Itoa(i)
	}
	diff := unifiedDiff(nil, many, "a", "b")
	assert.Equal(t, maxSchemaDiffLines+1, strings.Count(diff, "\n"))
	assert.True(t, strings.HasSuffix(diff, "… 53 more diff line(s)\n"))
}

func TestDiffMiddleFallsBackForHugeInputs(t *testing.T) {
	size := 2100 // 2100*2100 exceeds maxSchemaDiffCells
	a, b := make([]string, size), make([]string, size)
	for i := range a {
		a[i], b[i] = "a"+strconv.Itoa(i), "b"+strconv.Itoa(i)
	}
	ops := diffMiddle(a, b)
	require.Len(t, ops, 2*size)
	assert.Equal(t, byte('-'), ops[0].kind)
	assert.Equal(t, byte('+'), ops[size].kind)
}

func TestFenceRepoText(t *testing.T) {
	t.Setenv(envGitHubActions, "")
	local := actionsOutput{getenv: os.Getenv, random: zeroReader{}}
	text, err := fenceRepoText(local, "plain")
	require.NoError(t, err)
	assert.Equal(t, "plain\n", text)

	t.Setenv(envGitHubActions, trueValue)
	text, err = fenceRepoText(local, "::error::x\n")
	require.NoError(t, err)
	assert.Equal(t, fenced("::error::x\n"), text)

	_, err = fenceRepoText(actionsOutput{getenv: os.Getenv, random: strings.NewReader("")}, "x")
	require.Error(t, err, "without randomness there is no safe token")
}

func TestMarkdownCodeBlock(t *testing.T) {
	assert.Equal(t, "```diff\n-a\n+b\n```\n", markdownCodeBlock("diff", "-a\n+b"))
	assert.Equal(t, "````diff\n+x ``` y\n````\n", markdownCodeBlock("diff", "+x ``` y\n"), "the fence outgrows backtick runs in the text")
}

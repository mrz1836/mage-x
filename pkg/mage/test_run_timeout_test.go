package mage

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestApplyEnvOverridesTestRunTimeout tests that MAGE_X_TEST_RUN_TIMEOUT
// replaces test.run_timeout, and leaves test.timeout alone.
func TestApplyEnvOverridesTestRunTimeout(t *testing.T) {
	tests := []struct {
		name  string
		value string
		yaml  string
		want  string
	}{
		{name: "env sets it when yaml is empty", value: "30m", want: "30m"},
		{name: "env wins over yaml", value: "30m", yaml: "20m", want: "30m"},
		{name: "zero is a value", value: "0", yaml: "20m", want: "0"},
		{name: "empty env keeps the yaml value", value: "", yaml: "20m", want: "20m"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("MAGE_X_TEST_TIMEOUT", "")
			t.Setenv(EnvTestRunTimeout, tt.value)
			c := &Config{Test: TestConfig{Timeout: "7m", RunTimeout: tt.yaml}}

			applyEnvOverrides(c)

			assert.Equal(t, tt.want, c.Test.RunTimeout)
			assert.Equal(t, "7m", c.Test.Timeout)
		})
	}
}

// TestGoTestTimeout tests the command runner's limit for one whole go test
// command.
func TestGoTestTimeout(t *testing.T) {
	runner := &SecureCommandRunner{}
	tests := []struct {
		name       string
		runTimeout string
		args       []string
		want       time.Duration
	}{
		{name: "default", args: []string{"./..."}, want: 10 * time.Minute},
		{name: "a short -timeout keeps the default", args: []string{"-timeout", "2m", "./..."}, want: 10 * time.Minute},
		{name: "a long -timeout gets five minutes more", args: []string{"-timeout", "30m", "./..."}, want: 35 * time.Minute},
		{name: "-timeout=", args: []string{"-timeout=30m", "./..."}, want: 35 * time.Minute},
		{name: "--timeout", args: []string{"--timeout", "30m", "./..."}, want: 35 * time.Minute},
		{name: "-test.timeout=", args: []string{"-test.timeout=30m", "./..."}, want: 35 * time.Minute},
		{name: "the last -timeout counts", args: []string{"-timeout", "30m", "-timeout", "20m", "./..."}, want: 25 * time.Minute},
		{name: "-timeout 0 keeps the default", args: []string{"-timeout", "0", "./..."}, want: 10 * time.Minute},
		{name: "a -timeout that is no duration keeps the default", args: []string{"-timeout", "soon", "./..."}, want: 10 * time.Minute},
		{name: "a -timeout with no value keeps the default", args: []string{"./...", "-timeout"}, want: 10 * time.Minute},
		{name: "the test binary's own arguments don't count", args: []string{"./...", "-args", "-timeout", "30m"}, want: 10 * time.Minute},
		{name: "explicit", runTimeout: "45m", args: []string{"./..."}, want: 45 * time.Minute},
		{name: "explicit wins over -timeout", runTimeout: "20m", args: []string{"-timeout", "30m", "./..."}, want: 20 * time.Minute},
		{name: "zero disables the limit", runTimeout: "0", args: []string{"-timeout", "30m", "./..."}, want: 0},
		{name: "invalid falls back to the default", runTimeout: "soon", args: []string{"./..."}, want: 10 * time.Minute},
		{name: "negative falls back to the default", runTimeout: "-1m", args: []string{"./..."}, want: 10 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			TestSetConfig(&Config{Test: TestConfig{RunTimeout: tt.runTimeout}})
			t.Cleanup(TestResetConfig)

			assert.Equal(t, tt.want, runner.getCommandTimeout("go", append([]string{"test"}, tt.args...)))
			assert.Equal(t, 2*time.Minute, runner.getCommandTimeout("go", []string{"env"}),
				"other go commands keep their own limit")
		})
	}
}

// TestTestCommandsRejectInvalidRunTimeout tests that an invalid
// MAGE_X_TEST_RUN_TIMEOUT fails before anything runs.
func TestTestCommandsRejectInvalidRunTimeout(t *testing.T) {
	for _, value := range []string{"soon", "-1m", "600"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv(EnvTestRunTimeout, value)
			_, runner := setupGenerateProject(t, map[string]string{
				"go.mod": "module example.com/root\n\ngo 1.22\n",
			})

			err := Test{}.Unit()

			require.ErrorIs(t, err, errTestRunTimeoutInvalid)
			assert.Contains(t, err.Error(), EnvTestRunTimeout)
			assert.Empty(t, runner.calls)
		})
	}
}

// TestUnitHonorsRunTimeout runs a real go test, through the default command
// runner and through the CI one, and checks that MAGE_X_TEST_RUN_TIMEOUT stops a
// test that hangs, well before go test's own -timeout would, and that 0 lets
// the same test end.
func TestUnitHonorsRunTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go toolchain")
	}
	files := map[string]string{
		"go.mod": "module example.com/root\n\ngo 1.22\n",
		"slow_test.go": "package root\n\nimport (\n\t\"os\"\n\t\"testing\"\n\t\"time\"\n)\n\n" +
			"func TestSlow(t *testing.T) {\n\td, err := time.ParseDuration(os.Getenv(\"SLOW_FOR\"))\n" +
			"\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n\ttime.Sleep(d)\n}\n",
	}

	// The ci parameter decides CI mode, whatever CI variables are set.
	for _, ciMode := range []string{"ci=false", "ci=true"} {
		t.Run("a hanging test is stopped, "+ciMode, func(t *testing.T) {
			t.Setenv(EnvTestRunTimeout, "2s")
			t.Setenv("SLOW_FOR", "30s")
			setupGenerateProject(t, files)
			require.NoError(t, SetRunner(NewSecureCommandRunner()))

			started := time.Now()
			err := Test{}.Unit(ciMode)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "exceeded timeout of 2s")
			assert.Less(t, time.Since(started), 25*time.Second, "it is stopped before the test ends by itself")
		})

		t.Run("0 removes the limit, "+ciMode, func(t *testing.T) {
			t.Setenv(EnvTestRunTimeout, "0")
			t.Setenv("SLOW_FOR", "1s")
			setupGenerateProject(t, files)
			require.NoError(t, SetRunner(NewSecureCommandRunner()))

			require.NoError(t, Test{}.Unit(ciMode))
		})
	}
}

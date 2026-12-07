//go:build integration
// +build integration

package mage

import (
	"os"
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/mrz1836/mage-x/pkg/mage/testutil"
)

// GenerateTestSuite defines the test suite for Generate functions
type GenerateTestSuite struct {
	suite.Suite

	env      *testutil.TestEnvironment
	generate Generate
}

// SetupTest runs before each test
func (ts *GenerateTestSuite) SetupTest() {
	ts.env = testutil.NewTestEnvironment(ts.T())
	ts.env.CreateGoMod("test/module")
	ts.generate = Generate{}
	ts.T().Setenv("MAGE_X_BUILD_TAGS", "")
	ts.T().Setenv("MAGE_X_TEST_EXCLUDE_MODULES", "")
	ts.T().Setenv("MAGE_X_VERBOSE", "")
	TestResetConfig()
}

// TearDownTest runs after each test
func (ts *GenerateTestSuite) TearDownTest() {
	TestResetConfig()
	ts.env.Cleanup()
}

// runWithMockRunner runs fn with the suite's mock runner installed.
func (ts *GenerateTestSuite) runWithMockRunner(fn func() error) error {
	return ts.env.WithMockRunner(
		setTestRunner,
		func() any { return GetRunner() },
		fn,
	)
}

// TestGenerateDefault tests the Default method
func (ts *GenerateTestSuite) TestGenerateDefault() {
	ts.Run("no generate directives found", func() {
		// Create a Go file without generate directives
		ts.env.CreateFile("main.go", "package main\n\nfunc main() {}\n")

		ts.Require().NoError(ts.runWithMockRunner(ts.generate.Default))
		ts.env.Runner.AssertNotCalled(ts.T(), "RunCmd", "go", []string{"generate", "./..."})
	})

	ts.Run("generate directives found", func() {
		// Create a Go file with generate directives
		ts.env.CreateFile("generate.go", "package main\n\n//go:generate echo test\n\nfunc main() {}\n")

		// go generate covers every package of the module
		ts.env.Runner.On("RunCmd", "go", []string{"generate", "./..."}).Return(nil).Once()

		ts.Require().NoError(ts.runWithMockRunner(ts.generate.Default))
		ts.env.Runner.AssertExpectations(ts.T())
	})

	ts.Run("generate with build tags", func() {
		ts.T().Setenv("MAGE_X_BUILD_TAGS", "test,dev")
		TestResetConfig()

		// Create a Go file with generate directives
		ts.env.CreateFile("generate.go", "package main\n\n//go:generate echo test\n\nfunc main() {}\n")

		// Mock successful go generate command with tags
		ts.env.Runner.On("RunCmd", "go", []string{"generate", "-tags", "test,dev", "./..."}).Return(nil).Once()

		ts.Require().NoError(ts.runWithMockRunner(ts.generate.Default))
		ts.env.Runner.AssertExpectations(ts.T())
	})
}

// TestGenerateAll tests the All method
func (ts *GenerateTestSuite) TestGenerateAll() {
	ts.Run("successful generate all", func() {
		ts.env.CreateFile("generate.go", "package main\n\n//go:generate echo test\n\nfunc main() {}\n")

		// Mock successful go generate command for all packages
		ts.env.Runner.On("RunCmd", "go", []string{"generate", "./..."}).Return(nil).Once()

		ts.Require().NoError(ts.runWithMockRunner(ts.generate.All))
		ts.env.Runner.AssertExpectations(ts.T())
	})

	ts.Run("generate all with build tags", func() {
		ts.T().Setenv("MAGE_X_BUILD_TAGS", "integration")
		TestResetConfig()

		// Mock successful go generate command with tags
		ts.env.Runner.On("RunCmd", "go", []string{"generate", "-tags", "integration", "./..."}).Return(nil).Once()

		ts.Require().NoError(ts.runWithMockRunner(ts.generate.All))
		ts.env.Runner.AssertExpectations(ts.T())
	})
}

// TestGenerateMocks tests the Mocks method - simplified test
func (ts *GenerateTestSuite) TestGenerateMocks() {
	ts.Run("successful mock setup", func() {
		// Mock the mockgen installation and execution
		ts.env.Runner.On("RunCmd", "go", []string{"install", "github.com/golang/mock/mockgen@latest"}).Return(nil)

		err := ts.env.WithMockRunner(
			setTestRunner,
			func() any { return GetRunner() },
			func() error {
				return ts.generate.Mocks()
			},
		)

		ts.Require().NoError(err)
	})
}

// TestGenerateClean tests the Clean method
func (ts *GenerateTestSuite) TestGenerateClean() {
	ts.Run("no generated files to clean", func() {
		err := ts.env.WithMockRunner(
			setTestRunner,
			func() any { return GetRunner() },
			func() error {
				return ts.generate.Clean()
			},
		)

		ts.Require().NoError(err)
	})

	ts.Run("clean generated files", func() {
		// Create some mock generated files
		ts.env.CreateFile("test.pb.go", "// Generated file")
		ts.env.CreateFile("test_gen.go", "// Generated file")

		err := ts.env.WithMockRunner(
			setTestRunner,
			func() any { return GetRunner() },
			func() error {
				return ts.generate.Clean()
			},
		)

		ts.Require().NoError(err)
	})

	ts.Run("clean with custom patterns", func() {
		// Set custom patterns environment variable
		originalPatterns := os.Getenv("GENERATED_PATTERNS")
		defer func() {
			if err := os.Setenv("GENERATED_PATTERNS", originalPatterns); err != nil {
				ts.T().Logf("Failed to restore GENERATED_PATTERNS: %v", err)
			}
		}()
		if err := os.Setenv("GENERATED_PATTERNS", "*.custom.go,*_test_gen.go"); err != nil {
			ts.T().Fatalf("Failed to set GENERATED_PATTERNS: %v", err)
		}

		err := ts.env.WithMockRunner(
			setTestRunner,
			func() any { return GetRunner() },
			func() error {
				return ts.generate.Clean()
			},
		)

		ts.Require().NoError(err)
	})
}

// TestGenerateCode tests the Code method
func (ts *GenerateTestSuite) TestGenerateCode() {
	ts.Run("successful code generation", func() {
		// Mock successful go generate command
		ts.env.Runner.On("RunCmd", "go", []string{"generate", "./..."}).Return(nil)

		err := ts.env.WithMockRunner(
			setTestRunner,
			func() any { return GetRunner() },
			func() error {
				return ts.generate.Code()
			},
		)

		ts.Require().NoError(err)
	})
}

// testEchoGenerateMethod is a helper method to test Generate methods that use echo commands
func (ts *GenerateTestSuite) testEchoGenerateMethod(
	testName string,
	echoArgs []string,
	methodFunc func() error,
) {
	ts.Run(testName, func() {
		// Mock successful echo command
		ts.env.Runner.On("RunCmd", "echo", echoArgs).Return(nil)

		err := ts.env.WithMockRunner(
			setTestRunner,
			func() any { return GetRunner() },
			methodFunc,
		)

		ts.Require().NoError(err)
	})
}

// TestGenerateDocs tests the Docs method
func (ts *GenerateTestSuite) TestGenerateDocs() {
	ts.testEchoGenerateMethod(
		"successful docs generation",
		[]string{"Generating documentation"},
		func() error {
			return ts.generate.Docs()
		},
	)
}

// TestGenerateSwagger tests the Swagger method
func (ts *GenerateTestSuite) TestGenerateSwagger() {
	ts.testEchoGenerateMethod(
		"successful Swagger generation",
		[]string{"Generating Swagger docs"},
		func() error {
			return ts.generate.Swagger()
		},
	)
}

// TestGenerateOpenAPI tests the OpenAPI method
func (ts *GenerateTestSuite) TestGenerateOpenAPI() {
	ts.testEchoGenerateMethod(
		"successful OpenAPI generation",
		[]string{"Generating OpenAPI spec"},
		func() error {
			return ts.generate.OpenAPI()
		},
	)
}

// TestGenerateGraphQL tests the GraphQL method
func (ts *GenerateTestSuite) TestGenerateGraphQL() {
	ts.testEchoGenerateMethod(
		"successful GraphQL generation",
		[]string{"Generating GraphQL code"},
		func() error {
			return ts.generate.GraphQL()
		},
	)
}

// TestGenerateSQL tests the SQL method
func (ts *GenerateTestSuite) TestGenerateSQL() {
	ts.testEchoGenerateMethod(
		"successful SQL generation",
		[]string{"Generating SQL files"},
		func() error {
			return ts.generate.SQL()
		},
	)
}

// TestGenerateWire tests the Wire method
func (ts *GenerateTestSuite) TestGenerateWire() {
	ts.testEchoGenerateMethod(
		"successful Wire generation",
		[]string{"Generating wire files"},
		func() error {
			return ts.generate.Wire()
		},
	)
}

// TestGenerateConfig tests the Config method
func (ts *GenerateTestSuite) TestGenerateConfig() {
	ts.testEchoGenerateMethod(
		"successful Config generation",
		[]string{"Generating config files"},
		func() error {
			return ts.generate.Config()
		},
	)
}

// TestGenerateHelperFunctions tests the helper functions
func (ts *GenerateTestSuite) TestGenerateHelperFunctions() {
	ts.Run("generateDirectiveFiles function", func() {
		// Create files with and without generate directives
		ts.env.CreateFile("normal.go", "package main\n\nfunc main() {}\n")
		ts.env.CreateFile("with_generate.go", "package main\n\n//go:generate echo test\n\nfunc main() {}\n")

		files := generateDirectiveFiles(ModuleInfo{Path: ts.env.TempDir, Relative: "."})

		ts.Require().Equal([]string{"with_generate.go"}, files)
	})

	ts.Run("findInterfaces function", func() {
		// Test the findInterfaces function (simplified implementation)
		interfaces := findInterfaces()

		// Should return empty slice since it's a simplified implementation
		ts.Require().Empty(interfaces)
	})

	ts.Run("checkForGRPCService function", func() {
		// Test without any proto files
		hasService := checkForGRPCService()
		ts.Require().False(hasService)

		// Create a proto file with service
		ts.env.CreateFile("test.proto", "syntax = \"proto3\";\n\nservice TestService {\n  rpc Test() returns ();\n}\n")

		hasService = checkForGRPCService()
		ts.Require().True(hasService)
	})
}

// TestGenerateIntegration tests integration scenarios
func (ts *GenerateTestSuite) TestGenerateIntegration() {
	ts.Run("complete generation workflow", func() {
		// Create a Go file with generate directives
		ts.env.CreateFile("generate.go", "package main\n\n//go:generate echo test\n\nfunc main() {}\n")

		// Default and All run the same command
		ts.env.Runner.On("RunCmd", "go", []string{"generate", "./..."}).Return(nil).Twice()

		err := ts.runWithMockRunner(func() error {
			if err := ts.generate.Default(); err != nil {
				return err
			}
			return ts.generate.All()
		})

		ts.Require().NoError(err)
		ts.env.Runner.AssertExpectations(ts.T())
	})

	ts.Run("generation with environment variables", func() {
		ts.T().Setenv("MAGE_X_BUILD_TAGS", "test")
		ts.T().Setenv("MAGE_X_GENERATED_PATTERNS", "*.custom.go")
		TestResetConfig()

		// Create test files
		ts.env.CreateFile("generate.go", "package main\n\n//go:generate echo test\n\nfunc main() {}\n")
		ts.env.CreateFile("test.custom.go", "// Custom generated file")

		// Mock commands
		ts.env.Runner.On("RunCmd", "go", []string{"generate", "-tags", "test", "./..."}).Return(nil).Once()

		err := ts.runWithMockRunner(func() error {
			// Run generation with tags
			if err := ts.generate.Default(); err != nil {
				return err
			}
			// Clean with custom patterns
			return ts.generate.Clean()
		})

		ts.Require().NoError(err)
		ts.Require().False(ts.env.FileExists("test.custom.go"))
	})
}

// TestGenerateTestSuite runs the test suite
func TestGenerateTestSuite(t *testing.T) {
	suite.Run(t, new(GenerateTestSuite))
}

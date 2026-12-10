package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/prime-radiant-inc/slackline/config"
	"github.com/prime-radiant-inc/slackline/errs"
	slackpkg "github.com/prime-radiant-inc/slackline/slack"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(initCmd)
}

var initCmd = &cobra.Command{
	Use:   "init",
	Short: "Configure slackline with existing tokens",
	Long:  "Set up slackline on a new machine using tokens provisioned by an admin.",
	RunE:  runInit,
}

type initEnvInputs struct {
	botToken     string
	appToken     string
	workspaceURL string
}

// readEnvInputs checks environment variables for non-interactive init.
// Returns (nil, nil) if neither token var is set — interactive mode.
// Returns (nil, error) if exactly one token is set or a prefix is wrong.
// Returns (*initEnvInputs, nil) if both tokens are set and valid.
func readEnvInputs() (*initEnvInputs, error) {
	bot := os.Getenv("SLACKLINE_BOT_TOKEN")
	app := os.Getenv("SLACKLINE_APP_TOKEN")
	url := os.Getenv("SLACKLINE_WORKSPACE_URL")

	if bot == "" && app == "" {
		return nil, nil
	}
	if bot == "" || app == "" {
		return nil, &errs.SlackError{
			Code:   errs.Usage,
			Err:    errs.CodeMissingToken,
			Detail: "set both SLACKLINE_BOT_TOKEN and SLACKLINE_APP_TOKEN for non-interactive mode",
		}
	}
	if !slackpkg.TokenMatchesKind(bot, "xoxb-") {
		return nil, &errs.SlackError{
			Code:   errs.Usage,
			Err:    errs.CodeInvalidToken,
			Detail: "SLACKLINE_BOT_TOKEN must start with 'xoxb-'",
		}
	}
	if !slackpkg.TokenMatchesKind(app, "xapp-") {
		return nil, &errs.SlackError{
			Code:   errs.Usage,
			Err:    errs.CodeInvalidToken,
			Detail: "SLACKLINE_APP_TOKEN must start with 'xapp-'",
		}
	}
	return &initEnvInputs{botToken: bot, appToken: app, workspaceURL: url}, nil
}

func readInteractiveInitInputs(stdin io.Reader, output io.Writer) (*initEnvInputs, error) {
	reader := bufio.NewReader(stdin)

	_, _ = fmt.Fprint(output, "Workspace URL (e.g. https://myteam.slack.com): ")
	workspaceURL, _ := reader.ReadString('\n')
	workspaceURL = strings.TrimSpace(workspaceURL)

	botToken, err := readSecretLine(stdin, "Bot Token (xoxb-): ", output)
	if err != nil {
		return nil, err
	}
	if !slackpkg.TokenMatchesKind(botToken, "xoxb-") {
		return nil, &errs.SlackError{
			Code:   errs.Usage,
			Err:    errs.CodeInvalidToken,
			Detail: "Bot token must start with 'xoxb-'. You may have pasted the wrong token type.",
		}
	}

	appToken, err := readSecretLine(stdin, "App Token (xapp-): ", output)
	if err != nil {
		return nil, err
	}
	if !slackpkg.TokenMatchesKind(appToken, "xapp-") {
		return nil, &errs.SlackError{
			Code:   errs.Usage,
			Err:    errs.CodeInvalidToken,
			Detail: "App token must start with 'xapp-'. You may have pasted the wrong token type.",
		}
	}

	return &initEnvInputs{botToken: botToken, appToken: appToken, workspaceURL: workspaceURL}, nil
}

func runInit(cmd *cobra.Command, args []string) error {
	// Check for non-interactive mode via env vars before touching stdin.
	envInputs, err := readEnvInputs()
	if err != nil {
		return err
	}
	if envInputs != nil {
		api := slackpkg.NewClient(envInputs.botToken)
		authResp, authErr := api.AuthTest()
		if authErr != nil {
			if isAuthError(authErr) {
				return errs.AuthError(authErr.Error())
			}
			return &errs.SlackError{Code: errs.SlackAPI, Err: errs.CodeAuthTestFailed, Detail: fmt.Sprintf("Bot token validation failed: %v", authErr)}
		}

		cfgPath := cfgFile
		if cfgPath == "" {
			cfgPath = os.Getenv("SLACKLINE_CONFIG")
		}
		if cfgPath == "" {
			cfgPath = config.DefaultPath()
		}

		cfg := &config.Config{
			Version: 1,
			Workspace: config.Workspace{
				Name:   authResp.Team,
				TeamID: authResp.TeamID,
				URL:    envInputs.workspaceURL,
			},
			Bot: config.Bot{
				Name:     authResp.User,
				BotToken: envInputs.botToken,
				AppToken: envInputs.appToken,
			},
		}
		if err := config.Save(cfg, cfgPath); err != nil {
			return &errs.SlackError{Code: errs.Config, Err: errs.CodeSaveFailed, Detail: err.Error()}
		}

		fmt.Fprintf(os.Stderr, "\n✓ Config written to %s\n", cfgPath)
		fmt.Fprintf(os.Stderr, "  Bot: %s (via auth.test)\n", authResp.User)
		fmt.Fprintf(os.Stderr, "  Workspace: %s\n", authResp.Team)
		return nil
	}

	interactiveInputs, err := readInteractiveInitInputs(os.Stdin, os.Stdout)
	if err != nil {
		return err
	}

	// Validate bot token via auth.test
	api := slackpkg.NewClient(interactiveInputs.botToken)
	authResp, err := api.AuthTest()
	if err != nil {
		if isAuthError(err) {
			return errs.AuthError(err.Error())
		}
		return &errs.SlackError{Code: errs.SlackAPI, Err: errs.CodeAuthTestFailed, Detail: fmt.Sprintf("Bot token validation failed: %v", err)}
	}

	// Resolve config path: --config flag → SLACKLINE_CONFIG env → DefaultPath()
	cfgPath := cfgFile
	if cfgPath == "" {
		cfgPath = os.Getenv("SLACKLINE_CONFIG")
	}
	if cfgPath == "" {
		cfgPath = config.DefaultPath()
	}

	cfg := &config.Config{
		Version: 1,
		Workspace: config.Workspace{
			Name:   authResp.Team,
			TeamID: authResp.TeamID,
			URL:    interactiveInputs.workspaceURL,
		},
		Bot: config.Bot{
			Name:     authResp.User,
			BotToken: interactiveInputs.botToken,
			AppToken: interactiveInputs.appToken,
		},
	}

	if err := config.Save(cfg, cfgPath); err != nil {
		return &errs.SlackError{Code: errs.Config, Err: errs.CodeSaveFailed, Detail: err.Error()}
	}

	fmt.Fprintf(os.Stderr, "\n✓ Config written to %s\n", cfgPath)
	fmt.Fprintf(os.Stderr, "  Bot: %s (via auth.test)\n", authResp.User)
	fmt.Fprintf(os.Stderr, "  Workspace: %s\n", authResp.Team)

	return nil
}

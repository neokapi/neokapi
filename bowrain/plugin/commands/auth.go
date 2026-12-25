package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	clivenue "github.com/neokapi/neokapi/cli/venue"

	"github.com/neokapi/neokapi/core/termtext"
	venueauth "github.com/neokapi/neokapi/host/venue/auth"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	"github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/schema"
	"github.com/spf13/cobra"
)

var (
	authServerURL     string
	authUseDeviceCode bool
	authNoBrowser     bool
)

var authCmd = &cobra.Command{
	Use:   "auth",
	Short: "Log in to the server",
	Long:  "Log in, log out, or check your authentication status.",
}

var authLoginCmd = &cobra.Command{
	Use:   "login",
	Short: "Log in to the server",
	Long: `Log in to a Bowrain server. Opens your browser to sign in, and the browser
returns you to the terminal when you are done.

Over SSH, in CI, or with --use-device-code, login prints a URL and a code
instead: open the URL in a browser on any device and enter the code. With
--no-browser, login prints the sign-in URL instead of opening it; open it in a
browser on this machine.

Server URL is resolved from (first match wins):
  1. --server flag
  2. KAPI_SERVER_URL environment variable / server.url in ~/.config/kapi-server/kapi-server.yaml
  3. The server of the stored login on this machine
  4. The hosted service (https://app.bowrain.cloud); self-hosted deployments
     set KAPI_SERVER_URL or pass --server`,
	RunE: func(cmd *cobra.Command, args []string) error {
		_, err := performLogin(cmd, clivenue.ResolveServerURLOrDefault(authServerURL))
		return err
	},
}

// performLogin signs in and reports the result in this command tree's output
// format. The sign-in itself is host/venue/auth's. What a successful login
// prints is the caller's choice: `init` folds it into the project it is
// scaffolding rather than announcing it separately.
func performLogin(cmd *cobra.Command, serverURL string) (*config.StoredAuth, error) {
	stored, err := venueauth.PerformLogin(cmd.Context(), serverURL, venueauth.LoginOptions{
		Progress:   cmd.ErrOrStderr(),
		DeviceCode: authUseDeviceCode,
		NoBrowser:  authNoBrowser,
	})
	if err != nil {
		return nil, err
	}
	if err := output.Print(cmd, output.AuthLoginOutput{
		Server: serverURL,
		User:   stored.User.Email,
	}); err != nil {
		return nil, err
	}
	return stored, nil
}

var authLogoutCmd = &cobra.Command{
	Use:   "logout",
	Short: "Log out",
	RunE: func(cmd *cobra.Command, args []string) error {
		stored, loadErr := config.LoadAuth()
		serverURL := ""
		if loadErr == nil && stored != nil {
			serverURL = stored.ServerURL
		}
		if err := config.DeleteAuth(serverURL); err != nil {
			return fmt.Errorf("clear credentials: %w", err)
		}
		return output.Print(cmd, output.AuthLogoutOutput{WasLoggedIn: loadErr == nil})
	},
}

var authStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show login status",
	RunE: func(cmd *cobra.Command, args []string) error {
		stored, err := config.LoadAuth()
		if errors.Is(err, config.ErrServerURLConflict) {
			// A CI token whose server is in doubt: say why, rather than
			// reading it as no sign-in.
			return err
		}
		if err != nil {
			out := output.AuthStatusOutput{LoggedIn: false}
			return output.Print(cmd, out)
		}

		// In token mode (KAPI_SERVER_TOKEN, e.g. CI) LoadAuth carries only the
		// server + token, not a local profile. Fetch the user from the server so
		// status shows who you are instead of a blank user; degrade gracefully
		// (keep it blank) if the lookup fails.
		if stored.User.Email == "" && stored.AccessToken != "" && stored.ServerURL != "" {
			if u, ferr := apiclient.FetchUser(cmd.Context(), stored.ServerURL, stored.AccessToken); ferr == nil && u != nil {
				stored.User = config.StoredUser{ID: u.ID, Email: u.Email, Name: u.Name}
			}
		}

		var expiry *time.Time
		if !stored.Expiry.IsZero() {
			expiry = &stored.Expiry
		}

		out := output.AuthStatusOutput{
			LoggedIn:  true,
			Server:    stored.ServerURL,
			User:      stored.User.Email,
			UserID:    stored.User.ID,
			ExpiresAt: expiry,
		}
		if stored.User.Name != "" && stored.User.Name != stored.User.Email {
			out.User = stored.User.Name + " (" + stored.User.Email + ")"
		}

		return output.Print(cmd, out)
	},
}

var authClaimCmd = &cobra.Command{
	Use:   "claim [claim-token]",
	Short: "Claim a project into your workspace",
	Long: `Take ownership of a project by providing a claim token.

If no token is given, it is read from the project's sync state, and sent
only to the server it was issued by: the server you are logged in to must be
the one the sync state records.

When the project has been claimed already, in the browser for example, the
command connects this checkout to it.
Requires authentication (run 'kapi auth login' first).`,
	RunE: func(cmd *cobra.Command, args []string) error {
		stored, err := config.LoadAuth()
		if err != nil {
			return errors.New("not authenticated. Run: kapi auth login")
		}

		// issuedFor is the project the sync state's claim token was issued
		// for, empty for a token given as an argument.
		var claimToken, issuedFor string
		if len(args) > 0 {
			claimToken = args[0]
		} else {
			// Try to read the claim token from the project's sync cache.
			proj, err := requireProject(cmd)
			if err != nil {
				return fmt.Errorf("no claim token provided: %w", err)
			}
			cache := project.LoadSyncCache(proj.Layout)
			if cache.ClaimToken == "" {
				return errors.New("no claim token in the project sync cache. Provide token as argument")
			}
			// The token goes only to the server it was issued by.
			issued := config.NormalizeServerURL(cache.ServerURL)
			if issued == "" {
				return errors.New("the claim token in the project's sync state records no server it was issued by, so kapi does not send it; provide the token as an argument if you know where it belongs")
			}
			if issued != config.NormalizeServerURL(stored.ServerURL) {
				return fmt.Errorf("the claim token in the project's sync state was issued by %s, and you are logged in to %s; log in to %s to claim the project", cache.ServerURL, stored.ServerURL, cache.ServerURL)
			}
			claimToken, issuedFor = cache.ClaimToken, cache.ProjectID
		}

		result, err := claimProject(cmd.Context(), stored, claimToken)
		if refused, ok := errors.AsType[*apiclient.StatusError](err); ok {
			switch refused.Code {
			case claimTokenUnknown, claimTokenExpired:
				if issuedFor != "" {
					result, err = findClaimed(cmd.Context(), stored, issuedFor)
				}
			case claimedByAnother:
				err = errors.New("someone else has claimed this project. Ask them to add you to it, then run `kapi auth claim` again")
			}
		}
		if err != nil {
			return err
		}

		// Point the recipe's `server.url` at the workspace project.
		proj, err := requireProject(cmd)
		if err == nil && proj.Recipe.HasServer() {
			// The claim token in the sync cache is spent once the claim succeeds.
			if err := project.UpdateSyncCache(cmd.Context(), proj.Layout, func(c *project.SyncCache) { c.ClaimToken = "" }); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "Warning: the spent claim token is still in the sync state: %v\n", err)
			}
			if err := pointRecipeAtClaim(cmd.Context(), proj.RecipePath(), proj.Recipe.Server.ServerURL(), result.WorkspaceSlug, result.ProjectID); err != nil {
				return err
			}
		}

		return output.Print(cmd, result)
	},
}

// claimProject takes the project of claimToken into the signed-in person's
// workspace. A refusal is a *apiclient.StatusError.
func claimProject(ctx context.Context, signIn *config.StoredAuth, claimToken string) (output.AuthClaimOutput, error) {
	var out output.AuthClaimOutput
	body, _ := json.Marshal(map[string]string{"claim_token": claimToken})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, signIn.ServerURL+"/api/v1/projects/claim", bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+signIn.AccessToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := apiclient.PinnedHTTPClient(30 * time.Second).Do(req)
	if err != nil {
		return out, fmt.Errorf("claim request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return out, apiclient.NewStatusError("claim", resp.StatusCode, respBody)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, fmt.Errorf("decode claim response: %w", err)
	}
	return out, nil
}

// The server's errors for a claim that no second attempt can make. For any
// other the checkout's claim token still works, and the error says what the
// server said.
const (
	// claimTokenUnknown is a claim token the server does not hold. It keeps a
	// token until the project is claimed, or deleted unclaimed.
	claimTokenUnknown = "invalid claim token"
	// claimTokenExpired is a claim token past its time. Its project may be in a
	// workspace, when the claim that moved it there never finished.
	claimTokenExpired = "claim token expired"
	// claimedByAnother is a project in the workspace of somebody else.
	claimedByAnother = "project_claimed_by_another"
)

// findClaimed looks for a project whose claim token is spent in the
// workspaces of the signed-in person.
func findClaimed(ctx context.Context, signIn *config.StoredAuth, projectID string) (output.AuthClaimOutput, error) {
	id, err := apiclient.ProjectContextKey(ctx, signIn.ServerURL, signIn.AccessToken, "", projectID)
	var refused *apiclient.StatusError
	if errors.As(err, &refused) && (refused.StatusCode == http.StatusNotFound || refused.StatusCode == http.StatusForbidden) {
		return output.AuthClaimOutput{}, fmt.Errorf(
			"the project has been claimed or deleted, or its claim has expired, and none of your workspaces on %s holds it. If someone else claimed project %s, ask them to add you to it, then run `kapi auth claim` again. The server deletes a project that nobody claims in time: to start again, remove the `%s:` block from kapi.yaml and run `kapi init --server %s --anonymous`",
			signIn.ServerURL, projectID, schema.VenueKey, termtext.ShellArg(signIn.ServerURL))
	}
	if err != nil {
		return output.AuthClaimOutput{}, fmt.Errorf("look for project %s in your workspaces: %w", projectID, err)
	}
	return output.AuthClaimOutput{ProjectID: projectID, WorkspaceSlug: id.WorkspaceSlug, AlreadyClaimed: true}, nil
}

// pointRecipeAtClaim sets the recipe's server URL to the claimed project,
// reading, changing and writing the recipe under one hold of its lock
// (project.EditRecipe), so a change made to the recipe since the command read
// it is kept rather than refused. The claim has already happened on the
// server, so a recipe that still cannot be written fails the command and says
// what the person must set by hand.
func pointRecipeAtClaim(ctx context.Context, recipePath, serverURL, workspace, projectID string) error {
	want := project.FormatProjectURL(serverURL, workspace, projectID)
	_, err := project.EditRecipe(ctx, recipePath, func(r *project.Recipe) error {
		if !r.HasServer() {
			return fmt.Errorf("kapi.yaml no longer has a %s.url", schema.VenueKey)
		}
		r.Server.URL = project.FormatProjectURL(r.Server.ServerURL(), workspace, projectID)
		want = r.Server.URL
		return nil
	})
	if err != nil {
		return fmt.Errorf("the project is claimed on the server, but %s could not be updated: %w; set %s.url in it to %s", recipePath, err, schema.VenueKey, want)
	}
	return nil
}

func init() {
	authLoginCmd.Flags().StringVar(&authServerURL, "server", "", "server URL")
	authLoginCmd.Flags().BoolVar(&authUseDeviceCode, "use-device-code", false, "sign in with a code entered on any device, for a machine without a browser")
	authLoginCmd.Flags().BoolVar(&authNoBrowser, "no-browser", false, "print the sign-in URL instead of opening the browser")
	authLoginCmd.MarkFlagsMutuallyExclusive("use-device-code", "no-browser")
	authCmd.AddCommand(authLoginCmd)
	authCmd.AddCommand(authLogoutCmd)
	authCmd.AddCommand(authStatusCmd)
	addProjectFlag(authClaimCmd)
	authCmd.AddCommand(authClaimCmd)
	cli.RegisterCommandFactory(func(parent *cobra.Command, _ *cli.App) { parent.AddCommand(authCmd) })
}

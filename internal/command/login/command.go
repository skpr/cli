package login

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"

	"github.com/skpr/api/pb"
	"github.com/skratchdot/open-golang/open"
	"golang.org/x/oauth2"
	"golang.org/x/sync/errgroup"

	"github.com/skpr/cli/internal/aws/cognito/oidc/login"
	"github.com/skpr/cli/internal/client"
	"github.com/skpr/cli/internal/client/config"
	cache2 "github.com/skpr/cli/internal/client/credentials/cache"
)

// Command to login to the platform.
type Command struct {
	Callback string
}

// Run the login command.
func (cmd *Command) Run(ctx context.Context) error {
	log.Println("Connecting to cluster")

	config, err := config.New()
	if err != nil {
		return fmt.Errorf("could not create config: %w", err)
	}

	conn, err := client.Dial(config)
	if err != nil {
		return fmt.Errorf("could not connect to cluster: %w", err)
	}

	// @todo, We should not have to do this many function calls
	//        to setup a client.

	client := pb.NewLoginClient(conn)

	providerInfo, err := client.GetProviderInfo(ctx, &pb.LoginGetProviderInfoRequest{})
	if err != nil {
		return err
	}

	if providerInfo.Cognito == nil {
		return fmt.Errorf("unknown login provider")
	}

	log.Println("Found login provider information")

	// State is used to prevent CSRF, this is a random string.
	// It is attached to the request and returned in the response.
	state := rand.Text()

	// PKCE binds the authorization code to this login session, so an
	// intercepted code cannot be exchanged by anyone else.
	verifier := oauth2.GenerateVerifier()

	ctxReady, ready := context.WithCancel(context.Background())
	defer ready()

	server := login.NewServer(cmd.Callback)

	group, groupCtx := errgroup.WithContext(ctx)

	oath2Config := oauth2.Config{
		RedirectURL: cmd.Callback,
		ClientID:    providerInfo.Cognito.ClientID,
		// @todo, These should be managed at our API layer.
		// https://previousnext.atlassian.net/browse/SKPR-1001
		Scopes: []string{"openid email profile aws.cognito.signin.user.admin"},
		Endpoint: oauth2.Endpoint{
			AuthStyle: oauth2.AuthStyleInParams,
			AuthURL:   providerInfo.Cognito.AuthURL,
			TokenURL:  providerInfo.Cognito.TokenURL,
		},
	}

	// Complete the login before the callback server tells the browser whether
	// it succeeded.
	server.HandleResponse = func(ctx context.Context, resp login.Response) error {
		log.Println("Callback received")

		if resp.Error != "" {
			return fmt.Errorf("login failed: error_code=%s error_description=%s", resp.Error, resp.ErrorDescription)
		}

		// Ensure that we are secure.
		if resp.State != state {
			return errors.New("login callback returned an unexpected state, please try again")
		}

		token, err := oath2Config.Exchange(ctx, resp.Code, oauth2.VerifierOption(verifier))
		if err != nil {
			return fmt.Errorf("failed to login with code: %w", err)
		}

		// Store this information for later so we can generate temporary credentials.
		credentials := cache2.Credentials{
			Config: oath2Config,
			Token: cache2.Token{
				Refresh: token.RefreshToken,
			},
			Cognito: cache2.Cognito{
				Region:             providerInfo.Cognito.Region,
				IdentityPoolID:     providerInfo.Cognito.IdentityPoolID,
				IdentityProviderID: providerInfo.Cognito.IdentityProviderID,
			},
		}

		err = cache2.Set(config.API.Host(), credentials)
		if err != nil {
			return fmt.Errorf("failed to store credentials: %w", err)
		}

		return nil
	}

	group.Go(func() error {
		log.Println("Starting webserver for login callback")

		// Errors from HandleResponse come back from Run as they are, so they
		// are not wrapped again here.
		_, err := server.Run(groupCtx, ready)

		return err
	})

	group.Go(func() error {
		// Wait for the callback server to become ready. We also watch the group
		// so that a server which never becomes ready fails the command instead
		// of waiting here forever.
		select {
		case <-ctxReady.Done():
		case <-groupCtx.Done():
			return groupCtx.Err()
		}

		log.Println("Opening browser session")

		authURL := oath2Config.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.S256ChallengeOption(verifier))

		fmt.Println("Authentication URL:", authURL)

		return open.Run(authURL)
	})

	err = group.Wait()
	if err != nil {
		return fmt.Errorf("failed to wait for login: %w", err)
	}

	log.Println("Successfully stored temporary credentials")

	return nil
}

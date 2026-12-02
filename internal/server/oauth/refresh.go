package oauth

import (
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/tubblelive/star/internal/birthday"
	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/mfa"
	"github.com/tubblelive/star/internal/openid"
	"github.com/tubblelive/star/internal/server/common"
	"github.com/tubblelive/star/internal/session"
	"github.com/tubblelive/star/internal/token"
)

func refreshTokenGrant(ctx fiber.Ctx, form url.Values, application *database.Application) error {
	star := common.GetState(ctx)

	refreshToken := form.Get("refresh_token")
	if refreshToken == "" {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidRequest, "Missing refresh_token")
	}

	current := star.Database.GetSessionByToken(ctx, refreshToken)
	if current == nil {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "Unknown or expired refresh token")
	}

	sessionApp := star.Database.GetApplicationByID(ctx, current.ApplicationID)
	if sessionApp == nil {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "The application this refresh token was issued to no longer exists")
	}

	if application != nil && application.ID != sessionApp.ID {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "This refresh token was not issued to this client")
	}

	if application == nil && sessionApp.Kind == database.ApplicationKindConfidential {
		return invalidClient(ctx, false, "Confidential clients must authenticate")
	}

	if current.Status != database.SessionStateActive {
		slog.Warn("refresh token replay detected", "session", current.ID, "user", current.UserID)
		session.RevokeReplayedSession(ctx, star, current)

		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "This refresh token has been rotated")
	}

	if current.ExpiresAt.Before(time.Now()) {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "Unknown or expired refresh token")
	}

	scope := []string(current.Scopes)
	requested := strings.Fields(form.Get("scope"))

	if len(requested) > 0 {
		for _, value := range requested {
			if !slices.Contains(current.Scopes, value) {
				return writeTokenError(ctx, 400, Oauth2ErrorInvalidScope, "The requested scope exceeds the scope originally granted")
			}
		}

		scope = requested
	}

	resolution := openid.ResolveScopes(ctx, star.Database, sessionApp, scope)
	if len(scope) > 0 && len(resolution.Granted) == 0 {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidScope, "None of the scopes granted to this session are available anymore")
	}

	scope = resolution.Names()

	user := star.Database.GetUserByID(ctx, current.UserID)
	if user == nil {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "The user this refresh token was issued for no longer exists")
	}

	if !star.Database.UserCanAccessApplication(ctx, user.ID, sessionApp) {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "The user this refresh token was issued for can not access this application")
	}

	if required, err := mfa.IsEnrollmentRequired(ctx, star, user.ID); err != nil {
		return err
	} else if required {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "The user this refresh token was issued for must set up multi-factor authentication")
	}

	if star.Revocations.Revoked(time.Now().Unix(), current.FamilyID) {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "This refresh token has been revoked")
	}

	refreshed, err := session.RefreshSession(ctx, star, current, sessionApp.SessionDuration.Duration())
	if errors.Is(err, session.ErrSessionRotated) {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "This refresh token has been rotated")
	} else if errors.Is(err, session.ErrSessionExpired) {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "Unknown or expired refresh token")
	} else if errors.Is(err, session.ErrUserSuspended) {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "The user this refresh token was issued for is suspended")
	} else if errors.Is(err, session.ErrUserUnderReview) {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "The user this refresh token was issued for is pending an administrator review")
	} else if errors.Is(err, session.ErrServiceAccount) {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "The user this refresh token was issued for is a service account")
	} else if errors.Is(err, birthday.ErrAgeRestricted) {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "The user this refresh token was issued for does not meet the age requirement")
	} else if errors.Is(err, session.ErrImpersonationDenied) {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "The impersonator of this session is no longer permitted to impersonate this user")
	} else if err != nil {
		return err
	}

	claims := openid.UserClaims(ctx, star.Database, user, scope, star.Settings.Load().TrackBirthdays)
	accessToken, err := token.Create(ctx, star, refreshed, &token.Options{
		Application: sessionApp,
		Duration:    sessionApp.TokenDuration.Duration(),
		Scope:       scope,
		Audience:    resolution.Audiences(sessionApp.ID, star.DefaultApp.Load().ID),
		Claims:      claims,
	})

	if errors.Is(err, token.ErrSessionRevoked) {
		return writeTokenError(ctx, 400, Oauth2ErrorInvalidGrant, "This refresh token has been revoked")
	} else if err != nil {
		return err
	}

	response := tokenResponse{
		AccessToken:  string(accessToken),
		TokenType:    "Bearer",
		ExpiresIn:    int64(sessionApp.TokenDuration.Duration().Seconds()),
		RefreshToken: refreshed.Token,
		Scope:        strings.Join(scope, " "),
	}

	if openid.HasScope(scope, openid.ScopeOpenID) {
		idToken, err := token.CreateIDToken(star, refreshed, sessionApp, claims, nil)
		if err != nil {
			return err
		}

		response.IDToken = string(idToken)
	}

	return writeTokenResponse(ctx, response)
}

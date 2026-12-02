package server

import (
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/tubblelive/star/internal/audit"
	"github.com/tubblelive/star/internal/birthday"
	"github.com/tubblelive/star/internal/cache"
	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/login"
	"github.com/tubblelive/star/internal/mfa"
	"github.com/tubblelive/star/internal/passkey"
	"github.com/tubblelive/star/internal/password"
	"github.com/tubblelive/star/internal/server/common"
	"github.com/tubblelive/star/internal/server/middleware"
	"github.com/tubblelive/star/internal/server/types"
	"github.com/tubblelive/star/internal/session"
	"github.com/tubblelive/star/internal/state"
	"github.com/tubblelive/star/internal/tampering"
)

func loginRouter(router fiber.Router) {
	router.Post("/", middleware.RateLimit(10), middleware.RequireCaptcha, loginUser)
	router.Post("/totp", middleware.RateLimit(10), loginFlowTotp)
	router.Post("/backup", middleware.RateLimit(10), loginFlowBackupCode)
	router.Post("/password", middleware.RateLimit(10), loginFlowPassword)
	router.Post("/birthday", middleware.RateLimit(10), loginFlowBirthday)
	router.Post("/passkey/options", middleware.RateLimit(10), passkeyLoginOptions)
	router.Post("/passkey", middleware.RateLimit(10), loginPasskey)

	router.Get("/providers", getLoginProviders)
	router.Post("/provider/complete", middleware.RateLimit(10), completeProviderLogin)
	router.Get("/provider/:provider", middleware.RateLimit(10), startProviderLogin)
	router.Get("/provider/:provider/callback", providerLoginCallback)
	router.Post("/provider/:provider/callback", providerLoginCallback)
}

func findUserByIdentifier(ctx fiber.Ctx, identifier string) *database.User {
	star := common.GetState(ctx)

	if !strings.Contains(identifier, "@") {
		return star.Database.GetUserByName(ctx, identifier)
	}

	matches := star.Database.GetUsersByVerifiedEmail(ctx, identifier)
	if len(matches) != 1 {
		return nil
	}

	return &matches[0]
}

func loginUser(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	var request types.LoginRequest
	if err := ctx.Bind().Body(&request); err != nil {
		return err
	}

	hasher := star.PasswordHasher()
	user := findUserByIdentifier(ctx, request.Username)

	if user == nil {
		if err := hasher.SimulateVerify(ctx, request.Password); err != nil {
			return err
		}

		slog.Warn("login attempt failed", "reason", "unknown login identifier")
		audit.Log(ctx, audit.LoginFailed, audit.With("reason", "unknown_identifier"))
		return fiber.NewError(401, "Invalid username or password")
	}

	account := star.Database.GetInternalAccountByUserID(ctx, user.ID)
	if account == nil || account.Password == nil {
		if err := hasher.SimulateVerify(ctx, request.Password); err != nil {
			return err
		}

		slog.Warn("login attempt failed", "reason", "no internal account")
		audit.Log(ctx, audit.LoginFailed, audit.By(user), audit.With("reason", "no_password"))
		return fiber.NewError(401, "Invalid username or password")
	}

	attempt, err := login.ReserveAttempt(ctx, star, user.ID)
	if err != nil {
		return err
	}

	success, err := hasher.Verify(ctx, request.Password, *account.Password)
	if err != nil {
		if releaseErr := star.Database.ReleaseLoginAttempt(ctx, user.ID); releaseErr != nil {
			slog.Error("failed to release login attempt", "user", user.ID, "err", releaseErr)
		}

		return err
	}

	if !success {
		slog.Warn("login attempt failed", "reason", "invalid password")
		audit.Log(ctx, audit.LoginFailed, audit.By(user), audit.With("reason", "invalid_password"))
		login.ReportFailure(ctx, star, attempt, database.SecurityAlertPasswordBruteForce)
		return fiber.NewError(401, "Invalid username or password")
	}

	if err := star.Database.ReleaseLoginAttempt(ctx, user.ID); err != nil {
		return err
	}

	rehashPassword(ctx, star, account, request.Password)

	// We have successfully passed first factor at this point
	return continueLogin(ctx, star, user, account, "password")
}

func rehashPassword(ctx fiber.Ctx, star *state.StarServer, account *database.Account, plaintext string) {
	hasher := star.PasswordHasher()
	if account.PasswordAlg == hasher.Algorithm() && !hasher.NeedsRehash(*account.Password) {
		return
	}

	hashed, err := hasher.Hash(ctx, plaintext)
	if err != nil {
		slog.Warn("failed to rehash password", "account", account.ID, "algorithm", hasher.Algorithm(), "err", err)
		return
	}

	if err := star.Database.RehashPassword(ctx, account, hashed, hasher.Algorithm()); err != nil {
		slog.Error("failed to store rehashed password", "account", account.ID, "err", err)
		return
	}

	slog.Info("password rehashed", "account", account.ID, "from", account.PasswordAlg, "to", hasher.Algorithm())

	account.Password = &hashed
	account.PasswordAlg = hasher.Algorithm()
}

func continueLogin(ctx fiber.Ctx, star *state.StarServer, user *database.User, account *database.Account, method string) error {
	if err := star.Database.CheckUserIntegrity(ctx, user.ID); errors.Is(err, tampering.ErrTampered) {
		audit.Log(ctx, audit.LoginFailed, audit.By(user), audit.With("reason", "integrity_review"))
		return session.ErrUserUnderReview
	} else if err != nil {
		return err
	}

	factors, err := mfa.GetMFA(ctx, star, user.ID)
	if err != nil {
		slog.Error("login attempt failed", "reason", "critical mfa error has occurred", "err", err)
		return err
	}

	if len(factors) == 0 {
		// We have no MFA available, we have completed all factors
		stage, err := finishLogin(ctx, star, user, account, method)
		if err != nil {
			return err
		}

		return ctx.JSON(stage)
	}

	flow, err := login.CreateRequireMFAStage(ctx, star, user, account, factors)
	if err != nil {
		return err
	}

	return ctx.JSON(flow)
}

func loginFlowTotp(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	var request types.LoginFlowCodeRequest
	if err := ctx.Bind().Body(&request); err != nil {
		return err
	}

	loginFlow, err := pendingFlow(ctx, star, request.Flow, database.StageMFARequired)
	if err != nil {
		return err
	}

	totp := star.Database.GetUserTotp(ctx, loginFlow.UserID)
	if totp == nil {
		return fiber.NewError(400, "totp is not a valid factor")
	}

	if !totp.Verified {
		slog.Error("failed to attempt totp verification, totp was not verified but still attempted login with it", "user", loginFlow.UserID, "totp", totp.ID)
		return fiber.NewError(500, "totp is not verified, unable to continue")
	}

	attempt, err := login.ReserveMFAAttempt(ctx, star, loginFlow)
	if err != nil {
		return err
	}

	if err := mfa.VerifyTotp(ctx, star, totp, request.Code); errors.Is(err, mfa.ErrInvalidTotp) {
		return failMFAFlow(ctx, star, loginFlow, attempt, "totp", "Invalid authentication code, please try again")
	} else if err != nil {
		return err
	}

	return completeMFAFlow(ctx, star, loginFlow, "totp")
}

func loginFlowBackupCode(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	var request types.LoginFlowCodeRequest
	if err := ctx.Bind().Body(&request); err != nil {
		return err
	}

	loginFlow, err := pendingFlow(ctx, star, request.Flow, database.StageMFARequired)
	if err != nil {
		return err
	}

	attempt, err := login.ReserveMFAAttempt(ctx, star, loginFlow)
	if err != nil {
		return err
	}

	used, err := mfa.UseBackupCode(ctx, star, loginFlow.UserID, request.Code)
	if err != nil {
		return err
	} else if !used {
		return failMFAFlow(ctx, star, loginFlow, attempt, "backup_code", "Invalid backup code, please try again")
	}

	slog.Info("backup code used to sign in", "user", loginFlow.UserID)
	return completeMFAFlow(ctx, star, loginFlow, "backup_code")
}

func loginFlowPassword(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	var request types.LoginFlowPasswordRequest
	if err := ctx.Bind().Body(&request); err != nil {
		return err
	}

	loginFlow, err := pendingFlow(ctx, star, request.Flow, database.StagePasswordChange)
	if err != nil {
		return err
	}

	account := star.Database.GetInternalAccountByUserID(ctx, loginFlow.UserID)
	if account == nil || account.Password == nil {
		return login.ErrLoginFlowExpired
	}

	sanitized, err := password.ValidatePassword(request.Password, star.Settings.Load().GetPasswordSettings())
	if err != nil {
		return fiber.NewError(400, err.Error())
	}

	hasher := star.PasswordHasher()
	unchanged, err := hasher.Verify(ctx, sanitized, *account.Password)

	if err != nil {
		return err
	} else if unchanged {
		return fiber.NewError(400, "Your new password must be different from your current password")
	}

	hashed, err := hasher.Hash(ctx, sanitized)
	if err != nil {
		return err
	}

	completed, err := star.Database.CompleteRequiredPasswordChange(ctx, loginFlow, hashed, hasher.Algorithm())
	if err != nil {
		return err
	} else if !completed {
		return login.ErrLoginFlowExpired
	}

	cache.UpdateRevocations(ctx, star)

	ipAddress := star.ClientIP(ctx)
	slog.Info("required password change completed", "user", loginFlow.UserID, "ip_address", ipAddress)
	notifyPasswordChanged(ctx, star, loginFlow.UserID, ipAddress)
	audit.Log(ctx, audit.PasswordChangeRequired, audit.ByID(loginFlow.UserID))

	stage, err := completeUserLogin(ctx, star, loginFlow.UserID, loginFlow.AccountID, "password")
	if err != nil {
		return err
	}

	return ctx.JSON(stage)
}

func loginFlowBirthday(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	var request types.LoginFlowBirthdayRequest
	if err := ctx.Bind().Body(&request); err != nil {
		return err
	}

	loginFlow, err := pendingFlow(ctx, star, request.Flow, database.StageBirthday)
	if err != nil {
		return err
	}

	declared, err := birthday.Parse(&request.Birthday)
	if err != nil {
		return err
	}

	completed, err := star.Database.CompleteRequiredBirthday(ctx, loginFlow, declared)
	if err != nil {
		return err
	} else if !completed {
		return login.ErrLoginFlowExpired
	}

	audit.Log(ctx, audit.UserUpdate, audit.ByID(loginFlow.UserID), audit.With("fields", []string{"birthday"}))

	stage, err := completeUserLogin(ctx, star, loginFlow.UserID, loginFlow.AccountID, "birthday")
	if err != nil {
		return err
	}

	return ctx.JSON(stage)
}

func pendingFlow(ctx fiber.Ctx, star *state.StarServer, token string, stage database.LoginFlowStage) (*database.LoginFlow, error) {
	loginFlow := star.Database.GetLoginStageByToken(ctx, token)
	if loginFlow == nil || loginFlow.Stage == database.StageCompleted {
		return nil, fiber.NewError(400, "invalid login flow identifier provided")
	}

	if loginFlow.Stage != stage {
		return nil, fiber.NewError(400, "login flow is not waiting on this step")
	}

	if loginFlow.Attempts >= 5 || time.Since(loginFlow.CreatedAt) > time.Minute*10 {
		return nil, login.ErrLoginFlowExpired
	}

	if err := login.CheckLockout(ctx, star, loginFlow.UserID); err != nil {
		return nil, err
	}

	return loginFlow, nil
}

func failMFAFlow(ctx fiber.Ctx, star *state.StarServer, loginFlow *database.LoginFlow, attempt *login.MFAAttempt, method string, message string) error {
	audit.Log(ctx, audit.LoginFailed, audit.ByID(loginFlow.UserID), audit.With("reason", "invalid_code"), audit.With("method", method))

	if err := login.RecordMFAFailure(ctx, star, loginFlow, attempt); err != nil {
		return err
	}

	return fiber.NewError(401, message)
}

func passkeyLoginOptions(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	var request types.PasskeyOptionsRequest
	if err := ctx.Bind().Body(&request); err != nil {
		return err
	}

	if request.Flow == "" {
		challenge, options, err := passkey.BeginLogin(ctx, star)
		if err != nil {
			return err
		}

		return ctx.JSON(fiber.Map{
			"challenge": challenge,
			"options":   options,
		})
	}

	loginFlow, err := pendingFlow(ctx, star, request.Flow, database.StageMFARequired)
	if err != nil {
		return err
	}

	challenge, options, err := passkey.BeginMFA(ctx, star, loginFlow)
	if err != nil {
		return err
	}

	return ctx.JSON(fiber.Map{
		"challenge": challenge,
		"options":   options,
	})
}

func loginPasskey(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	var request types.PasskeyLoginRequest
	if err := ctx.Bind().Body(&request); err != nil {
		return err
	}

	if request.Flow == "" {
		userID, err := passkey.FinishLogin(ctx, star, request.Challenge, request.Credential)
		if err != nil {
			return err
		}

		stage, err := completeUserLogin(ctx, star, userID, nil, "passkey")
		if err != nil {
			return err
		}

		return ctx.JSON(stage)
	}

	loginFlow, err := pendingFlow(ctx, star, request.Flow, database.StageMFARequired)
	if err != nil {
		return err
	}

	if err := passkey.FinishMFA(ctx, star, request.Challenge, loginFlow, request.Credential); err != nil {
		return err
	}

	return completeMFAFlow(ctx, star, loginFlow, "passkey")
}

func completeUserLogin(ctx fiber.Ctx, star *state.StarServer, userID string, accountID *string, method string) (any, error) {
	user := star.Database.GetUserByID(ctx, userID)
	if user == nil {
		return nil, fiber.NewError(500, "failed to retrieve your user details from database")
	}

	var account *database.Account
	if accountID != nil {
		account = star.Database.GetAccountByID(ctx, *accountID)
	} else {
		account = star.Database.GetInternalAccountByUserID(ctx, userID)
	}

	return finishLogin(ctx, star, user, account, method)
}

func finishLogin(ctx fiber.Ctx, star *state.StarServer, user *database.User, account *database.Account, method string) (any, error) {
	suspension, err := star.Database.GetActiveSuspension(ctx, user.ID)
	if err != nil {
		return nil, err
	}

	if suspension != nil {
		slog.Warn("login attempt failed", "reason", "user is suspended", "user", user.ID)
		audit.Log(ctx, audit.LoginFailed, audit.By(user), audit.With("reason", "suspended"), audit.With("method", method))

		return nil, session.ErrUserSuspended
	}

	// User has completed every factor, let's run some last verifications
	if err := login.Preverify(ctx, star, user, account); err != nil {
		return nil, err
	}

	ageCheck := star.Settings.Load().GetAgePolicy().Check(user.Birthday)
	if errors.Is(ageCheck, birthday.ErrRequired) {
		return login.CreateRequireBirthdayStage(ctx, star, user, account)
	} else if ageCheck != nil {
		slog.Warn("login attempt failed", "reason", "user does not meet the minimum age", "user", user.ID)
		audit.Log(ctx, audit.LoginFailed, audit.By(user), audit.With("reason", "age_restricted"), audit.With("method", method))

		return nil, ageCheck
	}

	internal := star.Database.GetInternalAccountByUserID(ctx, user.ID)
	if internal != nil && internal.PasswordChangeRequired {
		return login.CreateRequirePasswordChangeStage(ctx, star, user, account)
	}

	stage, err := login.CreateSuccessfulStage(ctx, star, user, account)
	if err != nil {
		return nil, err
	}

	setSessionCookie(ctx, star, stage.Session)

	options := []audit.Option{audit.By(user), audit.With("method", method)}
	if account != nil && account.ProviderID != nil {
		options = append(options, audit.ViaProvider(*account.ProviderID))
	}

	audit.Log(ctx, audit.SessionStart, options...)

	return stage, nil
}

func completeMFAFlow(ctx fiber.Ctx, star *state.StarServer, loginFlow *database.LoginFlow, method string) error {
	stage, err := completeUserLogin(ctx, star, loginFlow.UserID, loginFlow.AccountID, method)
	if err != nil {
		return err
	}

	// Mark the stage as now complete
	loginFlow.Stage = database.StageCompleted
	if err := star.Database.UpdateLoginFlow(ctx, loginFlow); err != nil {
		return err
	}

	return ctx.JSON(stage)
}

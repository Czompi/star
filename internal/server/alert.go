package server

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/tubblelive/star/internal/audit"
	"github.com/tubblelive/star/internal/cache"
	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/openid"
	"github.com/tubblelive/star/internal/permission"
	"github.com/tubblelive/star/internal/server/common"
	"github.com/tubblelive/star/internal/server/middleware"
	"github.com/tubblelive/star/internal/server/request"
)

func alertRouter(router fiber.Router) {
	writeScope := middleware.RequireScope(openid.ScopeAdminAlertsWrite)
	resolvePermission := middleware.RequirePermission(permission.PermissionAdminResolveAlerts)

	router.Get("/", middleware.RequireAuth, middleware.RequireScope(openid.ScopeAdminAlertsRead), middleware.RequirePermission(permission.PermissionAdminReadAlerts), getSecurityAlerts)
	router.Post("/:alert/resolve", middleware.RequireAuth, writeScope, resolvePermission, resolveSecurityAlert)
	router.Post("/:alert/trust", middleware.RequireAuth, writeScope, resolvePermission, trustAlertRecord)
	router.Post("/:alert/discard", middleware.RequireAuth, writeScope, resolvePermission, discardAlertRecord)
}

func getSecurityAlerts(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	page, limit, err := request.GetPagination(ctx)
	if err != nil {
		return err
	}

	unresolved := ctx.Query("status") == "open"
	return ctx.JSON(star.Database.GetSecurityAlerts(ctx, unresolved, page, limit))
}

func openAlert(ctx fiber.Ctx) (*database.SecurityAlert, error) {
	star := common.GetState(ctx)

	alert := star.Database.GetSecurityAlertByID(ctx, ctx.Params("alert"))
	if alert == nil {
		return nil, fiber.NewError(404, "Security alert not found")
	} else if alert.ResolvedAt != nil {
		return nil, fiber.NewError(409, "This security alert has already been resolved")
	}

	return alert, nil
}

func closeAlert(ctx fiber.Ctx, alert *database.SecurityAlert, action audit.Action) error {
	star := common.GetState(ctx)

	user, err := request.GetUser(ctx)
	if err != nil {
		return err
	}

	resolved, err := star.Database.ResolveSecurityAlert(ctx, alert.ID, user.ID)
	if err != nil {
		return err
	} else if !resolved {
		return fiber.NewError(409, "This security alert has already been resolved")
	}

	audit.Log(ctx, action, audit.On(audit.TargetAlert, alert.ID, string(alert.Kind)), audit.With("data", alert.Data))
	return ctx.JSON(star.Database.GetSecurityAlertByID(ctx, alert.ID))
}

func resolveSecurityAlert(ctx fiber.Ctx) error {
	alert, err := openAlert(ctx)
	if err != nil {
		return err
	}

	return closeAlert(ctx, alert, audit.AlertResolve)
}

func alertRecord(alert *database.SecurityAlert) (string, string, error) {
	table, _ := alert.Data["table"].(string)
	record, _ := alert.Data["record"].(string)

	if table == "" || record == "" {
		return "", "", fiber.NewError(400, "This security alert does not reference a record")
	}

	return table, record, nil
}

func trustAlertRecord(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	alert, err := openAlert(ctx)
	if err != nil {
		return err
	}

	table, record, err := alertRecord(alert)
	if err != nil {
		return err
	}

	switch alert.Kind {
	case database.SecurityAlertUserTampered:
		err = star.Database.TrustUserSecurityState(ctx, record)
	case database.SecurityAlertRecordTampered:
		err = star.Database.TrustRecord(ctx, table, record)
	default:
		return fiber.NewError(400, "Only integrity alerts can trust a record")
	}

	if errors.Is(err, database.ErrRecordIntact) || errors.Is(err, database.ErrRecordMissing) {
		return closeAlert(ctx, alert, audit.AlertResolve)
	}

	if err := recordActionError(err); err != nil {
		return err
	}

	cache.UpdateCache(star)
	return closeAlert(ctx, alert, audit.AlertTrustRecord)
}

func recordActionError(err error) error {
	switch {
	case errors.Is(err, database.ErrRecordMissing):
		return fiber.NewError(409, "The record no longer exists, resolve the alert instead")
	case errors.Is(err, database.ErrRecordIntact):
		return fiber.NewError(409, "The record passes its integrity check now, resolve the alert instead")
	case errors.Is(err, database.ErrUnknownTable):
		return fiber.NewError(400, "This security alert does not reference a protected record")
	}

	return err
}

func discardAlertRecord(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	alert, err := openAlert(ctx)
	if err != nil {
		return err
	}

	if alert.Kind != database.SecurityAlertRecordTampered {
		return fiber.NewError(400, "Only tampered record alerts can discard a record")
	}

	table, record, err := alertRecord(alert)
	if err != nil {
		return err
	}

	if err := recordActionError(star.Database.DiscardRecord(ctx, table, record)); err != nil {
		return err
	}

	cache.UpdateCache(star)
	return closeAlert(ctx, alert, audit.AlertDiscardRecord)
}

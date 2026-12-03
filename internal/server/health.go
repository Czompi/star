package server

import (
	"github.com/gofiber/fiber/v3"
	"github.com/tubblelive/star/internal/server/common"
	"github.com/tubblelive/star/internal/server/types"
)

func healthRouter(router fiber.Router) {
	router.Get("/", healthHandler)
}

func healthHandler(ctx fiber.Ctx) error {
	return ctx.SendString("OK")
}

func statusHandler(ctx fiber.Ctx) error {
	star := common.GetState(ctx)

	return ctx.JSON(types.StatusResponse{
		Restoring: star.Restoring.Load(),
	})
}

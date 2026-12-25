package router

import (
	"fmt"

	"opencsg.com/csghub-server/builder/instrumentation"

	"github.com/gin-contrib/pprof"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"opencsg.com/csghub-server/accounting/handler"
	"opencsg.com/csghub-server/api/middleware"
	bldmq "opencsg.com/csghub-server/builder/mq"
	"opencsg.com/csghub-server/common/config"
)

func NewAccountRouter(config *config.Config, mqFactory bldmq.MessageQueueFactory) (*gin.Engine, error) {
	r := gin.New()
	r.Use(middleware.SystemIdentityBoundary(config))
	middleware.SetInfraMiddleware(r, config, instrumentation.Account)
	needAPIKey := middleware.NeedAPIKey(config)
	//add router for golang pprof
	debugGroup := r.Group("/debug", needAPIKey)
	pprof.RouteRegister(debugGroup, "pprof")
	r.Use(middleware.Authenticator(config, middleware.WithAllowMultiSyncAccountingDownload))
	err := createCustomValidator()
	if err != nil {
		return nil, fmt.Errorf("error create validator, error: %w", err)
	}
	apiGroup := r.Group("/api/v1/accounting")
	adminGroup := apiGroup.Group("/admin")

	// metering
	meterHandler, err := handler.NewMeteringHandler()
	if err != nil {
		return nil, fmt.Errorf("error creating multi sync handler, error: %w", err)
	}
	createMeteringRoutes(apiGroup, meterHandler)
	err = createAdvancedRoutes(apiGroup, adminGroup, config, mqFactory)
	if err != nil {
		return nil, fmt.Errorf("error creating accounting advanced routes, error:%w", err)
	}

	return r, nil
}

func createMeteringRoutes(apiGroup *gin.RouterGroup, meterHandler *handler.MeteringHandler) {
	meterGroup := apiGroup.Group("/metering")
	{
		meterGroup.GET("/:id/statements", meterHandler.QueryMeteringStatementByUserID)
		meterGroup.GET("/stat", meterHandler.QueryMeteringStatByDate)
		meterGroup.GET("/:id/statistics", meterHandler.QueryStatisticsByUserID)
		meterGroup.GET("/:id/statistics/instance", meterHandler.QueryStatisticsDetailByUserID)
		meterGroup.GET("/:id/summary", meterHandler.QueryStatisticsSummary)
	}
}

func createCustomValidator() error {
	if v, ok := binding.Validator.Engine().(*validator.Validate); ok {
		if err := v.RegisterValidation("optional_date_format", OptionalDateFormat); err != nil {
			return fmt.Errorf("fail to register custom validation functions:%w", err)
		}
		if err := v.RegisterValidation("year_month_format", OptionalYearMonthFormat); err != nil {
			return fmt.Errorf("fail to register custom validation functions:%w", err)
		}
		if err := v.RegisterValidation("phone_format", OptionalPhoneFormat); err != nil {
			return fmt.Errorf("fail to register custom validation functions:%w", err)
		}
		return nil // Return nil if no error occurred during registration of custom validation functions
	} else {
		return fmt.Errorf("fail to register custom validation functions")
	}
}

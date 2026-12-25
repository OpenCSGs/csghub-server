package accounting

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type AccountingClient interface {
	QueryAllUsersBalance(per, page int) (any, error)
	QueryBalanceByUserID(userUUID string) (any, error)
	ListStatementByUserIDAndTime(req types.ActStatementsReq) (any, error)
	ListBillsByUserIDAndDate(req types.ActStatementsReq) (any, error)
	ListBillsDetailByUserID(req types.AcctBillsDetailReq) (any, error)
	// GetAutoUsage returns the automatic-routing usage statistics of one user.
	GetAutoUsage(req types.AutoUsageReq) (any, error)
	RechargeAccountingUser(userID string, req types.RechargeReq) (any, error)
	DeductBonusAccountingUser(userID string, req types.DeductBonusReq) (any, error)
	CreateOrUpdateQuota(currentUser string, req types.AcctQuotaReq) (any, error)
	GetQuotaByID(currentUser string) (any, error)
	CreateQuotaStatement(currentUser string, req types.AcctQuotaStatementReq) (any, error)
	GetQuotaStatement(currentUser string, req types.AcctQuotaStatementReq) (any, error)
	QueryPricesBySKUType(currentUser string, req types.AcctPriceListReq) (any, error)
	QueryPricesBySkuTypeAndKinds(currentUser string, req types.AcctPriceListByKindsReq) (any, error)
	QueryTimeRulePrices(currentUser string, req types.AcctPriceListByKindsReq) (any, error)
	QueryDistinctPrices(currentUser string, req types.AcctPriceDistinctListReq) (any, error)
	GetPriceByID(currentUser string, id int64) (any, error)
	CreatePrice(currentUser string, req types.AcctPriceCreateReq) (any, error)
	BatchCreatePrice(currentUser string, req types.AcctPriceBatchCreateReq) (any, error)
	UpdatePrice(currentUser string, req types.AcctPriceUpdateReq, id int64) (any, error)
	DeletePrice(currentUser string, id int64) (any, error)
	ListPriceTimeRules(currentUser string, per, page int) (any, error)
	GetPriceTimeRule(currentUser string, id int64) (any, error)
	CreatePriceTimeRule(currentUser string, req types.AcctPriceTimeRuleReq) (any, error)
	UpdatePriceTimeRule(currentUser string, id int64, req types.AcctPriceTimeRuleReq) (any, error)
	DeletePriceTimeRule(currentUser string, id int64) (any, error)
	ListHolidayCalendars(region string, year int) (any, error)
	ImportHolidayCalendar(req types.AcctHolidayImportReq) (any, error)
	AddHolidayCalendarDay(req types.AcctHolidayDayReq) (any, error)
	UpdateHolidayCalendarDay(id int64, req types.AcctHolidayDayReq) (any, error)
	DeleteHolidayCalendarDay(id int64) (any, error)
	ListMeteringsByUserIDAndTime(req types.ActStatementsReq) (any, error)
	CreateOrder(currentUser string, req types.AcctOrderCreateReq) (any, error)
	ListRecharge(req types.AcctRechargeListReq) (any, error)
	ListRecharges(req types.RechargesIndexReq) (any, error)
	StatementsIndex(req types.ActStatementsReq) (any, error)
	TokenReportIndex(req types.TokenReportReq) (any, error)
	ListPresents(ctx context.Context, req types.PresentsIndexReq) (any, error)
	GetOrderDetailByID(currentUser string, id int64) (any, error)
	OffLinePrice(req types.AcctPriceOffLineReq) (any, error)
	QueryStatisticsByUserID(req types.AcctBillsReq) (any, error)
	QueryStatisticsDetailByUserID(req types.AcctBillsDetailReq) (any, error)
	GetStatisticsSummary(req types.AcctBillsReq) (any, error)
	// token plan
	CreateTokenPlan(req types.AcctTokenPlanCreateReq) (any, error)
	GetTokenPlan(req types.AcctTokenPlanGetReq) (any, error)
	UpdateTokenPlan(req types.AcctTokenPlanUpdateReq) (any, error)
	DeleteTokenPlan(req types.AcctTokenPlanDelReq) (any, error)
	ListTokenPlans(req types.AcctTokenPlanListReq) (any, error)
	SummaryTokenPlans() (any, error)
	ListPlansForNS(req types.AcctTokenPlanNSListReq) (any, error)
	ListHistoryForNS(req types.AcctTokenPlanHistoryReq) (any, error)
	ListPeriodsForNS(req types.AcctTokenPlanPeriodsReq) (*types.AcctTokenPlanPeriodsResp, error)
	ListInstancesForAdmin(req types.AcctTokenPlanInstanceListReq) (*types.AcctTokenPlanInstanceListResp, error)
	ListPeriodsForInstance(req types.AcctTokenPlanInstancePeriodsReq) (*types.AcctTokenPlanPeriodsResp, error)
	PurchasePlanForNS(req types.AcctTokenPlanPurchaseReq) (any, error)
	GetCurrentSubForNS(req types.AcctTokenPlanNSGetReq) (any, error)
	CancelPlanForNS(req types.AcctTokenPlanCancelReq) (any, error)
	UpgradePlanForNS(req types.AcctTokenPlanUpgradeReq) (any, error)
	UpdatePlanForNS(req types.AcctTokenPlanUpdateNSReq) (any, error)
	// voucher
	CreateVoucher(req types.CreateVoucherReq) (any, error)
	ListVouchers(req types.VoucherFilter) (any, error)
	GetVoucher(currentUser string, id int64) (any, error)
	UpdateVoucher(req types.UpdateVoucherReq, id int64) (any, error)
	RevokeVoucher(currentUser string, id int64) (any, error)
	GetVoucherDashboardForNS(req types.VoucherDashboardReq) (any, error)
	GetVoucherBillForNS(req types.VoucherBillReq) (any, error)
	GetVoucherBillByID(id int64, req types.VoucherBillByIDReq) (any, error)
	ListVouchersForNS(req types.VoucherNamespaceFilter) (any, error)
	GetVoucherDashboard(req types.VoucherDashboardReq) (any, error)
	// discount
	CreateDiscount(req types.CreateDiscountReq) (any, error)
	ListDiscounts(req types.DiscountFilter) (any, error)
	GetDiscount(currentUser string, id int64) (any, error)
	UpdateDiscount(req types.UpdateDiscountReq, id int64) (any, error)
	RevokeDiscount(currentUser string, id int64) (any, error)
	ListDiscountsForNS(req types.DiscountNamespaceFilter) (any, error)
	// present activity
	PresentAccountingUser(ctx context.Context, userID string, req types.ActivityReq) (any, error)
	PresentNewRegisterUser(userID string, req types.NewUserPresentReq) (any, error)
}
type accountingClientImpl struct {
	remote    *url.URL
	client    *http.Client
	authToken string
}

func NewAccountingClient(config *config.Config) (*accountingClientImpl, error) {
	remoteURL := fmt.Sprintf("%s:%d", config.Accounting.Host, config.Accounting.Port)
	parsedURL, err := url.Parse(remoteURL)
	if err != nil {
		return nil, err
	}
	return &accountingClientImpl{
		remote:    parsedURL,
		client:    http.DefaultClient,
		authToken: config.APIToken,
	}, nil
}

func (ac *accountingClientImpl) ListMeteringsByUserIDAndTime(req types.ActStatementsReq) (any, error) {
	subUrlPath := fmt.Sprintf("/metering/%s/statements?current_user=%s&scene=%d&instance_name=%s&start_time=%s&end_time=%s&per=%d&page=%d", req.UserUUID, req.CurrentUser, req.Scene, req.InstanceName, url.QueryEscape(req.StartTime), url.QueryEscape(req.EndTime), req.Per, req.Page)
	return ac.handleResponse(ac.doRequest(http.MethodGet, subUrlPath, nil))
}

// Helper method to execute the actual HTTP request and read the response.
func (ac *accountingClientImpl) doRequest(method, subPath string, data any) (*http.Response, error) {
	return ac.doRequestWithContext(context.Background(), method, subPath, data)
}

// doRequestWithContext is doRequest bound to ctx: the request is canceled when
// ctx ends, so a caller's deadline also bounds an unresponsive accounting
// service.
func (ac *accountingClientImpl) doRequestWithContext(ctx context.Context, method, subPath string, data any) (*http.Response, error) {
	urlPath := fmt.Sprintf("%s%s%s", ac.remote, "/api/v1/accounting", subPath)
	var buf io.Reader
	if data != nil {
		jsonData, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		buf = bytes.NewBuffer(jsonData)
	}

	req, err := http.NewRequestWithContext(ctx, method, urlPath, buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ac.authToken)

	resp, err := ac.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == 404 {
		return nil, errorx.ErrDatabaseNoRows
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errData any
		bodyErr := json.NewDecoder(resp.Body).Decode(&errData)
		if bodyErr != nil {
			return nil, fmt.Errorf("unexpected http status code: %d, %w", resp.StatusCode, bodyErr)
		}

		errMap, mapOK := errData.(map[string]any)
		if mapOK {
			code, codeOK := errMap["code"].(string)
			if codeOK && errorx.IsValidErrorCode(code) {
				errCtx := errorx.Ctx().Set("detail", errData)
				// Surface the downstream context (e.g. plan_name) so the
				// localized API layer can render the same message template.
				if downstreamCtx, ok := errMap["context"].(map[string]any); ok {
					for key, value := range downstreamCtx {
						errCtx = errCtx.Set(key, value)
					}
				}
				return nil, errorx.ParseError(code, errorx.NewCustomError("SYS-ERR", 0, err, nil), errCtx)
			}
		}
		return nil, fmt.Errorf("unexpected http status and error: %d, %v", resp.StatusCode, errData)
	}

	return resp, nil
}

func (ac *accountingClientImpl) handleResponse(response *http.Response, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	if response != nil && response.Body != nil {
		defer response.Body.Close()
	}
	var res struct {
		Msg  string `json:"msg"`
		Data any    `json:"data"`
	}
	err = json.NewDecoder(response.Body).Decode(&res)
	if err != nil {
		return nil, err
	}
	return res.Data, nil
}

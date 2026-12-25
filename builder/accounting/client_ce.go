//go:build !ee && !saas

package accounting

import (
	"context"

	"opencsg.com/csghub-server/common/types"
)

func (ac *accountingClientImpl) QueryAllUsersBalance(per, page int) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) QueryBalanceByUserID(userUUID string) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListStatementByUserIDAndTime(req types.ActStatementsReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListBillsByUserIDAndDate(req types.ActStatementsReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListBillsDetailByUserID(req types.AcctBillsDetailReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) RechargeAccountingUser(userID string, req types.RechargeReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) DeductBonusAccountingUser(userID string, req types.DeductBonusReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) PresentAccountingUser(_ context.Context, userID string, req types.ActivityReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) PresentNewRegisterUser(userID string, req types.NewUserPresentReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) CreateOrUpdateQuota(currentUser string, req types.AcctQuotaReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetQuotaByID(currentUser string) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) CreateQuotaStatement(currentUser string, req types.AcctQuotaStatementReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetQuotaStatement(currentUser string, req types.AcctQuotaStatementReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) QueryPricesBySKUType(currentUser string, req types.AcctPriceListReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) QueryPricesBySkuTypeAndKinds(currentUser string, req types.AcctPriceListByKindsReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) QueryDistinctPrices(currentUser string, req types.AcctPriceDistinctListReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetPriceByID(currentUser string, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) CreatePrice(currentUser string, req types.AcctPriceCreateReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) BatchCreatePrice(currentUser string, req types.AcctPriceBatchCreateReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) UpdatePrice(currentUser string, req types.AcctPriceUpdateReq, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) DeletePrice(currentUser string, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) QueryTimeRulePrices(currentUser string, req types.AcctPriceListByKindsReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListPriceTimeRules(currentUser string, per, page int) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetPriceTimeRule(currentUser string, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) CreatePriceTimeRule(currentUser string, req types.AcctPriceTimeRuleReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) UpdatePriceTimeRule(currentUser string, id int64, req types.AcctPriceTimeRuleReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) DeletePriceTimeRule(currentUser string, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListHolidayCalendars(region string, year int) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ImportHolidayCalendar(req types.AcctHolidayImportReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) AddHolidayCalendarDay(req types.AcctHolidayDayReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) UpdateHolidayCalendarDay(id int64, req types.AcctHolidayDayReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) DeleteHolidayCalendarDay(id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) CreateOrder(currentUser string, req types.AcctOrderCreateReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListRecharge(req types.AcctRechargeListReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListRecharges(req types.RechargesIndexReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) StatementsIndex(req types.ActStatementsReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) TokenReportIndex(req types.TokenReportReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListPresents(_ context.Context, req types.PresentsIndexReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetOrderDetailByID(currentUser string, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) CreateVoucher(req types.CreateVoucherReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListVouchers(req types.VoucherFilter) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetVoucher(currentUser string, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) UpdateVoucher(req types.UpdateVoucherReq, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) RevokeVoucher(currentUser string, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetVoucherDashboardForNS(req types.VoucherDashboardReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetVoucherBillForNS(req types.VoucherBillReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetVoucherBillByID(id int64, req types.VoucherBillByIDReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListVouchersForNS(req types.VoucherNamespaceFilter) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetVoucherDashboard(req types.VoucherDashboardReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) OffLinePrice(req types.AcctPriceOffLineReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) QueryStatisticsByUserID(req types.AcctBillsReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) QueryStatisticsDetailByUserID(req types.AcctBillsDetailReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetStatisticsSummary(req types.AcctBillsReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) CreateTokenPlan(req types.AcctTokenPlanCreateReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetTokenPlan(req types.AcctTokenPlanGetReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) UpdateTokenPlan(req types.AcctTokenPlanUpdateReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) DeleteTokenPlan(req types.AcctTokenPlanDelReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListTokenPlans(req types.AcctTokenPlanListReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) SummaryTokenPlans() (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListPlansForNS(req types.AcctTokenPlanNSListReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListHistoryForNS(req types.AcctTokenPlanHistoryReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListPeriodsForNS(req types.AcctTokenPlanPeriodsReq) (*types.AcctTokenPlanPeriodsResp, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListInstancesForAdmin(req types.AcctTokenPlanInstanceListReq) (*types.AcctTokenPlanInstanceListResp, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListPeriodsForInstance(req types.AcctTokenPlanInstancePeriodsReq) (*types.AcctTokenPlanPeriodsResp, error) {
	return nil, nil
}

func (ac *accountingClientImpl) PurchasePlanForNS(req types.AcctTokenPlanPurchaseReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetCurrentSubForNS(req types.AcctTokenPlanNSGetReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) CancelPlanForNS(req types.AcctTokenPlanCancelReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) UpgradePlanForNS(req types.AcctTokenPlanUpgradeReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) UpdatePlanForNS(req types.AcctTokenPlanUpdateNSReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) CreateDiscount(req types.CreateDiscountReq) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListDiscounts(req types.DiscountFilter) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) GetDiscount(currentUser string, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) UpdateDiscount(req types.UpdateDiscountReq, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) RevokeDiscount(currentUser string, id int64) (any, error) {
	return nil, nil
}

func (ac *accountingClientImpl) ListDiscountsForNS(req types.DiscountNamespaceFilter) (any, error) {
	return nil, nil
}

// GetAutoUsage is a SaaS-only capability; other editions expose no automatic
// routing statistics.
func (ac *accountingClientImpl) GetAutoUsage(req types.AutoUsageReq) (any, error) {
	return nil, nil
}

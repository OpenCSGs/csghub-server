package utils

import "opencsg.com/csghub-server/common/types"

func IsUseVoucher(scene types.SceneType) bool {
	switch scene {
	case types.SceneModelInference,
		types.SceneSpace,
		types.SceneModelFinetune,
		types.SceneEvaluation,
		// token scenes are payable with token and universal vouchers
		types.SceneModelServerless,
		types.SceneMultiModalServerless:
		return true
	default:
		return false
	}
}

func IsNeedCalculateBill(scene types.SceneType) bool {
	switch scene {
	case types.SceneModelInference,
		types.SceneSpace,
		types.SceneModelFinetune,
		types.SceneEvaluation,
		types.SceneModelServerless,
		types.SceneMultiModalServerless,
		// types.SceneStarship, deprecated
		// types.SceneGuiAgent, deprecated
		types.ScenePortalCharge,
		types.SceneCashCharge,
		types.SceneDatasetPurchase,
		types.SceneDatasetSaleIncome:
		return true
	default:
		return false
	}
}

func IsNeedExtractHardware(scene types.SceneType) bool {
	switch scene {
	case types.SceneModelInference,
		types.SceneSpace,
		types.SceneModelFinetune,
		types.SceneEvaluation:
		return true
	default:
		return false
	}
}

func GetSkuUnitTypeByScene(scene types.SceneType) types.SkuUnitType {
	switch scene {
	case types.SceneModelInference:
		return types.UnitMinute
	case types.SceneSpace:
		return types.UnitMinute
	case types.SceneModelFinetune:
		return types.UnitMinute
	case types.SceneMultiSync:
		return types.UnitRepo
	case types.SceneEvaluation:
		return types.UnitMinute
	case types.SceneModelServerless:
		return types.UnitToken
	case types.SceneStarship:
		return types.UnitToken
	case types.SceneGuiAgent:
		return types.UnitToken
	default:
		return types.UnitMinute
	}
}

func GetSKUTypeByScene(scene types.SceneType) types.SKUType {
	switch scene {
	case types.SceneModelInference:
		return types.SKUCSGHub
	case types.SceneSpace:
		return types.SKUCSGHub
	case types.SceneModelFinetune:
		return types.SKUCSGHub
	case types.SceneMultiSync:
		return types.SKUCSGHub
	case types.SceneEvaluation:
		return types.SKUCSGHub
	case types.SceneModelServerless:
		return types.SKUCSGHub
	case types.SceneMultiModalServerless:
		return types.SKUCSGHub
	case types.SceneStarship:
		return types.SKUStarship
	case types.SceneGuiAgent:
		return types.SKUStarship
	}
	return types.SKUReserve
}

func IsNeedCheckMeteringInMinute(scene types.SceneType, valueType types.ChargeValueType) bool {
	switch scene {
	case types.SceneModelInference,
		types.SceneSpace,
		types.SceneModelFinetune,
		types.SceneEvaluation,
		types.SceneModelServerless:
		switch valueType {
		case types.TimeDurationMinType:
			return true
		default:
			return false
		}
	default:
		return false
	}
}

func IsNeedCheckUserSubscription(scene types.SceneType) bool {
	// Hardware compute resources and aigateway token usage both take the
	// subscription price discount when the namespace has an active plan.
	switch types.SceneType(scene) {
	case types.SceneModelInference,
		types.SceneSpace,
		types.SceneModelFinetune,
		types.SceneEvaluation,
		types.SceneModelServerless,
		types.SceneMultiModalServerless:
		return true
	default:
		return false
	}
}

func IsGetTokenID(scene types.SceneType) bool {
	switch scene {
	case types.SceneModelServerless,
		types.SceneMultiModalServerless:
		return true
	}
	return false
}

// IsChargeScene reports whether the scene is a recharge (balance-increasing)
// event rather than a consumption event. Recharge scenes have positive value
// (money added to the balance); consumption scenes have negative value. The
// daily summary rollup excludes recharge scenes so the consumption report only
// reflects actual usage.
func IsChargeScene(scene types.SceneType) bool {
	switch scene {
	case types.ScenePortalCharge, types.SceneCashCharge:
		return true
	default:
		return false
	}
}

// NonConsumptionSceneValues returns the scene values that are not consumption
// events and must stay out of the daily consumption summary rollup: recharges
// (balance-increasing, see IsChargeScene) and balance adjustments that reduce
// the balance without any resource usage (SceneAdminDeductBonus deducts bonus
// balance administratively, SceneExpiredNewUserPresent auto-expires a
// registration present) — neither may ever surface as consumption.
func NonConsumptionSceneValues() []int {
	return []int{
		int(types.ScenePortalCharge),
		int(types.SceneCashCharge),
		int(types.SceneAdminDeductBonus),
		int(types.SceneExpiredNewUserPresent),
	}
}

// APIConsumptionSceneValues returns the scene values that represent API
// (serverless token) consumption rather than compute resource consumption. The
// admin consumption report (compute resource operations report) excludes them;
// they are surfaced in the token report (model API operations report) instead.
// Mirrors IsGetTokenID, which selects these same two scenes for token billing.
func APIConsumptionSceneValues() []int {
	return []int{int(types.SceneModelServerless), int(types.SceneMultiModalServerless)}
}

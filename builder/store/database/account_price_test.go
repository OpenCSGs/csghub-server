package database_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAccountPriceStore_Create(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPrice)

	ctx := context.TODO()

	store := database.NewAccountPriceStoreWithDB(db)
	created, err := store.Create(ctx, database.AccountPrice{
		SkuDesc: "sku",
	})
	require.Nil(t, err)
	require.Equal(t, "sku", created.SkuDesc)

	r := &database.AccountPrice{}
	err = db.Core.NewSelect().Model(r).Where("id=?", created.ID).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "sku", r.SkuDesc)

}

func TestAccountPriceStore_Update(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPrice)

	ctx := context.TODO()

	store := database.NewAccountPriceStoreWithDB(db)
	c, err := store.Create(ctx, database.AccountPrice{
		SkuDesc: "sku",
	})
	require.Nil(t, err)

	c.SkuDesc = "new_sku"
	_, err = store.Update(ctx, *c)
	require.Nil(t, err)

	r := &database.AccountPrice{}
	err = db.Core.NewSelect().Model(r).Where("id=?", c.ID).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "new_sku", r.SkuDesc)

}

func TestAccountPriceStore_Delete(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPrice)

	ctx := context.TODO()

	store := database.NewAccountPriceStoreWithDB(db)
	c, err := store.Create(ctx, database.AccountPrice{
		SkuDesc: "sku",
	})
	require.Nil(t, err)

	err = store.Delete(ctx, *c)
	require.Nil(t, err)

	r := &database.AccountPrice{}
	err = db.Core.NewSelect().Model(r).Where("id=?", c.ID).Scan(ctx)
	require.NotNil(t, err)
}

func TestAccountPriceStore_GetByID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPrice)

	ctx := context.TODO()

	store := database.NewAccountPriceStoreWithDB(db)
	c, err := store.Create(ctx, database.AccountPrice{
		SkuDesc: "sku",
	})
	require.Nil(t, err)

	g, err := store.GetByID(ctx, c.ID)
	require.Nil(t, err)
	require.Equal(t, "sku", g.SkuDesc)

}

func TestAccountPriceStore_GetLatestByTime(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPrice)
	ctx := context.TODO()

	store := database.NewAccountPriceStoreWithDB(db)

	prices := []*database.AccountPrice{
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r",
			SkuUnitType: "u", SkuDesc: "a", SkuStatus: types.SkuStatusEnabled, Resolution: "low",
		},
		{
			SkuType: types.SKUReserve, SkuKind: types.SKUPackageAddon, ResourceID: "r",
			SkuUnitType: "u", SkuDesc: "b", SkuStatus: types.SkuStatusEnabled, Resolution: "low",
		},
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r",
			SkuUnitType: "u", SkuDesc: "c", SkuStatus: types.SkuStatusEnabled, Resolution: "low",
		},
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUTimeSpan, ResourceID: "r",
			SkuUnitType: "u", SkuDesc: "d", SkuStatus: types.SkuStatusEnabled, Resolution: "low",
		},
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r",
			SkuUnitType: "u", SkuDesc: "e", SkuStatus: types.SkuStatusEnabled, Resolution: "low",
		},
	}

	dt := time.Now()
	times := []time.Time{
		dt.Add(-3 * time.Hour), dt.Add(6 * time.Hour),
		dt.Add(2 * time.Hour), dt.Add(1 * time.Hour),
		dt.Add(12 * time.Hour),
	}

	for i, p := range prices {
		p.CreatedAt = times[i]
	}

	for _, p := range prices {
		_, err := db.Core.NewInsert().Model(p).Exec(ctx)
		require.Nil(t, err)
	}

	p, err := store.GetLatestByTime(ctx, types.AcctPriceQueryReq{
		SkuType:     types.SKUCSGHub,
		ResourceID:  "r",
		PriceTime:   dt.Add(8 * time.Hour),
		SkuKind:     types.SKUPackageAddon,
		SkuUnitType: []string{"u"},
	})
	require.Nil(t, err)
	require.Equal(t, "c", p.SkuDesc)

}

func TestAccountPriceStore_ListBySkuType(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPrice)
	ctx := context.TODO()

	store := database.NewAccountPriceStoreWithDB(db)

	prices := []*database.AccountPrice{
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r",
			SkuUnitType: "u", SkuDesc: "a", SkuStatus: types.SkuStatusEnabled,
		},
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "c",
			SkuUnitType: "u", SkuDesc: "b", SkuStatus: types.SkuStatusEnabled,
		},
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPayAsYouGo, ResourceID: "r",
			SkuUnitType: "u", SkuDesc: "c", SkuStatus: types.SkuStatusEnabled,
		},
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPayAsYouGo, ResourceID: "r",
			SkuUnitType: "u", SkuDesc: "d", SkuStatus: types.SkuStatusDisabled,
		},
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPayAsYouGo, ResourceID: "r",
			SkuUnitType: "u", SkuDesc: "e", SkuStatus: types.SkuStatusDisabled,
		},
		{
			SkuType: types.SKUReserve, SkuKind: types.SKUPackageAddon, ResourceID: "r",
			SkuUnitType: "u", SkuDesc: "f", SkuStatus: types.SkuStatusEnabled,
		},
	}

	namesFunc := func(prices []database.AccountPrice) string {
		names := []string{}
		for _, p := range prices {
			names = append(names, p.SkuDesc)
		}
		return strings.Join(names, "/")
	}

	for _, p := range prices {
		_, err := db.Core.NewInsert().Model(p).Exec(ctx)
		require.Nil(t, err)
	}

	data, count, err := store.ListBySkuType(ctx, types.AcctPriceListDBReq{
		SkuType:   types.SKUCSGHub,
		SkuStatus: types.SkuStatusEnabled,
		Page:      1,
		Per:       10,
	})
	require.Nil(t, err)
	require.Equal(t, 3, count)
	require.Equal(t, 3, len(data))
	require.Equal(t, "c/b/a", namesFunc(data))

	data, count, err = store.ListBySkuType(ctx, types.AcctPriceListDBReq{
		SkuType:   types.SKUCSGHub,
		SkuKind:   types.SKUPackageAddon,
		SkuStatus: types.SkuStatusEnabled,
		Page:      1,
		Per:       10,
	})
	require.Nil(t, err)
	require.Equal(t, 2, count)
	require.Equal(t, 2, len(data))
	require.Equal(t, "b/a", namesFunc(data))

	data, count, err = store.ListBySkuType(ctx, types.AcctPriceListDBReq{
		SkuType:    types.SKUCSGHub,
		SkuKind:    types.SKUPackageAddon,
		ResourceID: []string{"r"},
		SkuStatus:  types.SkuStatusEnabled,
		Page:       1,
		Per:        10,
	})
	require.Nil(t, err)
	require.Equal(t, 1, count)
	require.Equal(t, 1, len(data))
	require.Equal(t, "a", namesFunc(data))

}

func TestAccountPriceStore_ListBySkuType_WithSort(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPrice)

	ctx := context.TODO()

	store := database.NewAccountPriceStoreWithDB(db)

	prices := []*database.AccountPrice{
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r1",
			SkuUnitType: "u", SkuDesc: "a", SkuStatus: types.SkuStatusEnabled,
		},
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r3",
			SkuUnitType: "u", SkuDesc: "b", SkuStatus: types.SkuStatusEnabled,
		},
		{
			SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r2",
			SkuUnitType: "u", SkuDesc: "c", SkuStatus: types.SkuStatusEnabled,
		},
	}

	for _, p := range prices {
		_, err := store.Create(ctx, *p)
		require.Nil(t, err)
	}

	data, count, err := store.ListBySkuType(ctx, types.AcctPriceListDBReq{
		SkuType:   types.SKUCSGHub,
		Page:      1,
		Per:       10,
		SortBy:    "resource_id",
		SortOrder: "DESC",
	})
	require.Nil(t, err)
	require.Equal(t, 3, count)
	require.Equal(t, 3, len(data))
	require.Equal(t, "b/c/a", func(prices []database.AccountPrice) string {
		names := []string{}
		for _, p := range prices {
			names = append(names, p.SkuDesc)
		}
		return strings.Join(names, "/")
	}(data))
}

func TestAccountPriceStore_ListByIds(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPrice)
	ctx := context.TODO()

	store := database.NewAccountPriceStoreWithDB(db)

	price1 := &database.AccountPrice{
		SkuType:          1,
		SkuPrice:         100,
		SkuUnit:          10,
		SkuDesc:          "sku1",
		ResourceID:       "resource1",
		SkuUnitType:      "unit1",
		SkuPriceCurrency: "USD",
		SkuKind:          1,
		Quota:            "quota1",
		SkuPriceID:       1,
	}
	price2 := &database.AccountPrice{
		SkuType:          2,
		SkuPrice:         200,
		SkuUnit:          20,
		SkuDesc:          "sku2",
		ResourceID:       "resource2",
		SkuUnitType:      "unit2",
		SkuPriceCurrency: "EUR",
		SkuKind:          2,
		Quota:            "quota2",
		SkuPriceID:       2,
	}

	_, err := db.Core.NewInsert().Model(price1).Exec(ctx)
	require.Nil(t, err)
	_, err = db.Core.NewInsert().Model(price2).Exec(ctx)
	require.Nil(t, err)

	ids := []int64{price1.ID, price2.ID}
	result, err := store.ListByIds(ctx, ids)
	require.Nil(t, err)

	require.Equal(t, 2, len(result))

	for _, price := range result {
		if price.Id == price1.ID {
			require.Equal(t, price1.SkuType, price.SkuType)
			require.Equal(t, price1.SkuKind, price.SkuKind)
		} else if price.Id == price2.ID {
			require.Equal(t, price2.SkuType, price.SkuType)
			require.Equal(t, price2.SkuKind, price.SkuKind)
		}
	}
}

// TestAccountPriceStore_BatchCreate owns setup and SQL expectations for each selected scenario.
func TestAccountPriceStore_BatchCreate(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountPrice.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountPrice)

		ctx := context.TODO()

		store := database.NewAccountPriceStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "disable old enabled prices and keep latest", Run: func() {
			old1, err := store.Create(ctx, database.AccountPrice{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r1",
				SkuDesc: "old_1", SkuStatus: types.SkuStatusEnabled,
			})
			require.Nil(t, err)

			old2, err := store.Create(ctx, database.AccountPrice{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r1",
				SkuDesc: "old_2", SkuStatus: types.SkuStatusEnabled,
			})
			require.Nil(t, err)

			old3, err := store.Create(ctx, database.AccountPrice{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r2",
				SkuDesc: "old_3", SkuStatus: types.SkuStatusEnabled,
			})
			require.Nil(t, err)

			prices := []database.AccountPrice{
				{
					SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r1",
					SkuDesc: "new_1", SkuStatus: types.SkuStatusEnabled,
				},
				{
					SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r2",
					SkuDesc: "new_2", SkuStatus: types.SkuStatusEnabled,
				},
			}

			result, err := store.BatchCreate(ctx, prices)
			require.Nil(t, err)
			require.Equal(t, 2, len(result))
			require.Equal(t, "new_1", result[0].SkuDesc)
			require.Equal(t, "new_2", result[1].SkuDesc)

			r1 := &database.AccountPrice{}
			err = db.Core.NewSelect().Model(r1).Where("id=?", old1.ID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.SkuStatusDisabled, r1.SkuStatus)

			r2 := &database.AccountPrice{}
			err = db.Core.NewSelect().Model(r2).Where("id=?", old2.ID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.SkuStatusDisabled, r2.SkuStatus)

			r3 := &database.AccountPrice{}
			err = db.Core.NewSelect().Model(r3).Where("id=?", old3.ID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.SkuStatusDisabled, r3.SkuStatus)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "no existing enabled prices", Run: func() {
			prices := []database.AccountPrice{
				{
					SkuType: types.SKUReserve, SkuKind: types.SKUPayAsYouGo, ResourceID: "r3",
					SkuDesc: "fresh_1", SkuStatus: types.SkuStatusEnabled,
				},
			}

			result, err := store.BatchCreate(ctx, prices)
			require.Nil(t, err)
			require.Equal(t, 1, len(result))
			require.Equal(t, "fresh_1", result[0].SkuDesc)
		}})
		return fixtureCases
	})
}

func TestAccountPriceStore_BatchCreate_Empty(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPrice)

	ctx := context.TODO()

	store := database.NewAccountPriceStoreWithDB(db)

	result, err := store.BatchCreate(ctx, nil)
	require.Nil(t, err)
	require.Nil(t, result)
}

// TestAccountPriceStore_ListBySkuTypeAndKinds owns setup and SQL expectations for each selected scenario.
func TestAccountPriceStore_ListBySkuTypeAndKinds(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountPrice.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountPrice)

		ctx := context.TODO()

		store := database.NewAccountPriceStoreWithDB(db)

		prices := []*database.AccountPrice{
			{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r1",
				SkuUnitType: "u", SkuDesc: "a", SkuStatus: types.SkuStatusEnabled,
			},
			{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPackageAddon, ResourceID: "r2",
				SkuUnitType: "u", SkuDesc: "b", SkuStatus: types.SkuStatusEnabled,
			},
			{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPayAsYouGo, ResourceID: "r1",
				SkuUnitType: "u", SkuDesc: "c", SkuStatus: types.SkuStatusEnabled,
			},
			{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPayAsYouGo, ResourceID: "r2",
				SkuUnitType: "u", SkuDesc: "d", SkuStatus: types.SkuStatusEnabled,
			},
			{
				SkuType: types.SKUReserve, SkuKind: types.SKUPackageAddon, ResourceID: "r1",
				SkuUnitType: "u", SkuDesc: "e", SkuStatus: types.SkuStatusEnabled,
			},
		}

		for _, p := range prices {
			_, err := store.Create(ctx, *p)
			require.Nil(t, err)
		}

		namesFunc := func(prices []database.AccountPrice) string {
			names := []string{}
			for _, p := range prices {
				names = append(names, p.SkuDesc)
			}
			return strings.Join(names, "/")
		}

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list by sku_type and multiple sku_kinds", Run: func() {
			result, err := store.ListBySkuTypeAndKinds(ctx, types.AcctPriceListByKindsReq{
				SkuType:  types.SKUCSGHub,
				SkuKinds: []types.SKUKind{types.SKUPackageAddon, types.SKUPayAsYouGo},
			})
			require.Nil(t, err)
			require.Equal(t, 4, len(result))
			require.Equal(t, "c/a/d/b", namesFunc(result))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list by sku_type and single sku_kind", Run: func() {
			result, err := store.ListBySkuTypeAndKinds(ctx, types.AcctPriceListByKindsReq{
				SkuType:  types.SKUCSGHub,
				SkuKinds: []types.SKUKind{types.SKUPackageAddon},
			})
			require.Nil(t, err)
			require.Equal(t, 2, len(result))
			require.Equal(t, "a/b", namesFunc(result))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list with resource_id filter", Run: func() {
			result, err := store.ListBySkuTypeAndKinds(ctx, types.AcctPriceListByKindsReq{
				SkuType:    types.SKUCSGHub,
				SkuKinds:   []types.SKUKind{types.SKUPackageAddon, types.SKUPayAsYouGo},
				ResourceID: "r1",
			})
			require.Nil(t, err)
			require.Equal(t, 2, len(result))
			require.Equal(t, "c/a", namesFunc(result))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list by different sku_type", Run: func() {
			result, err := store.ListBySkuTypeAndKinds(ctx, types.AcctPriceListByKindsReq{
				SkuType:  types.SKUReserve,
				SkuKinds: []types.SKUKind{types.SKUPackageAddon},
			})
			require.Nil(t, err)
			require.Equal(t, 1, len(result))
			require.Equal(t, "e", namesFunc(result))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list with non-existent resource_id", Run: func() {
			result, err := store.ListBySkuTypeAndKinds(ctx, types.AcctPriceListByKindsReq{
				SkuType:    types.SKUCSGHub,
				SkuKinds:   []types.SKUKind{types.SKUPackageAddon},
				ResourceID: "non_existent",
			})
			require.Nil(t, err)
			require.Equal(t, 0, len(result))
		}})
		return fixtureCases
	})
}

// TestAccountPriceStore_OffLineBySkuTypeAndResourceID owns setup and SQL expectations for each selected scenario.
func TestAccountPriceStore_OffLineBySkuTypeAndResourceID(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountPrice.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountPrice)

		ctx := context.TODO()

		store := database.NewAccountPriceStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "disable enabled prices matching sku_type and resource_id", Run: func() {
			p1, err := store.Create(ctx, database.AccountPrice{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPayAsYouGo, ResourceID: "r1",
				SkuDesc: "price_1", SkuStatus: types.SkuStatusEnabled,
			})
			require.Nil(t, err)

			p2, err := store.Create(ctx, database.AccountPrice{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPromptToken, ResourceID: "r1",
				SkuDesc: "price_2", SkuStatus: types.SkuStatusEnabled,
			})
			require.Nil(t, err)

			err = store.OffLineBySkuTypeAndResourceID(ctx, types.AcctPriceOffLineReq{
				SkuType:    types.SKUCSGHub,
				ResourceID: "r1",
			})
			require.Nil(t, err)

			r1 := &database.AccountPrice{}
			err = db.Core.NewSelect().Model(r1).Where("id=?", p1.ID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.SkuStatusDisabled, r1.SkuStatus)

			r2 := &database.AccountPrice{}
			err = db.Core.NewSelect().Model(r2).Where("id=?", p2.ID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.SkuStatusDisabled, r2.SkuStatus)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "do not affect prices with different sku_type", Run: func() {
			p1, err := store.Create(ctx, database.AccountPrice{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPayAsYouGo, ResourceID: "r2",
				SkuDesc: "csghub_price", SkuStatus: types.SkuStatusEnabled,
			})
			require.Nil(t, err)

			p2, err := store.Create(ctx, database.AccountPrice{
				SkuType: types.SKUReserve, SkuKind: types.SKUPayAsYouGo, ResourceID: "r2",
				SkuDesc: "reserve_price", SkuStatus: types.SkuStatusEnabled,
			})
			require.Nil(t, err)

			err = store.OffLineBySkuTypeAndResourceID(ctx, types.AcctPriceOffLineReq{
				SkuType:    types.SKUCSGHub,
				ResourceID: "r2",
			})
			require.Nil(t, err)

			r1 := &database.AccountPrice{}
			err = db.Core.NewSelect().Model(r1).Where("id=?", p1.ID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.SkuStatusDisabled, r1.SkuStatus)

			r2 := &database.AccountPrice{}
			err = db.Core.NewSelect().Model(r2).Where("id=?", p2.ID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.SkuStatusEnabled, r2.SkuStatus)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "do not affect prices with different resource_id", Run: func() {
			p1, err := store.Create(ctx, database.AccountPrice{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPayAsYouGo, ResourceID: "r3",
				SkuDesc: "target_price", SkuStatus: types.SkuStatusEnabled,
			})
			require.Nil(t, err)

			p2, err := store.Create(ctx, database.AccountPrice{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPayAsYouGo, ResourceID: "r4",
				SkuDesc: "other_price", SkuStatus: types.SkuStatusEnabled,
			})
			require.Nil(t, err)

			err = store.OffLineBySkuTypeAndResourceID(ctx, types.AcctPriceOffLineReq{
				SkuType:    types.SKUCSGHub,
				ResourceID: "r3",
			})
			require.Nil(t, err)

			r1 := &database.AccountPrice{}
			err = db.Core.NewSelect().Model(r1).Where("id=?", p1.ID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.SkuStatusDisabled, r1.SkuStatus)

			r2 := &database.AccountPrice{}
			err = db.Core.NewSelect().Model(r2).Where("id=?", p2.ID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.SkuStatusEnabled, r2.SkuStatus)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "do not affect already disabled prices", Run: func() {
			p1, err := store.Create(ctx, database.AccountPrice{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPayAsYouGo, ResourceID: "r5",
				SkuDesc: "enabled_price", SkuStatus: types.SkuStatusEnabled,
			})
			require.Nil(t, err)

			// Manually insert a disabled price (bypassing Create's auto-disable logic)
			p2 := &database.AccountPrice{
				SkuType: types.SKUCSGHub, SkuKind: types.SKUPayAsYouGo, ResourceID: "r5",
				SkuDesc: "already_disabled", SkuStatus: types.SkuStatusDisabled,
			}
			_, err = db.Core.NewInsert().Model(p2).Exec(ctx)
			require.Nil(t, err)

			err = store.OffLineBySkuTypeAndResourceID(ctx, types.AcctPriceOffLineReq{
				SkuType:    types.SKUCSGHub,
				ResourceID: "r5",
			})
			require.Nil(t, err)

			r1 := &database.AccountPrice{}
			err = db.Core.NewSelect().Model(r1).Where("id=?", p1.ID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.SkuStatusDisabled, r1.SkuStatus)

			r2 := &database.AccountPrice{}
			err = db.Core.NewSelect().Model(r2).Where("id=?", p2.ID).Scan(ctx)
			require.Nil(t, err)
			require.Equal(t, types.SkuStatusDisabled, r2.SkuStatus)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "no matching enabled prices does not return error", Run: func() {
			err := store.OffLineBySkuTypeAndResourceID(ctx, types.AcctPriceOffLineReq{
				SkuType:    types.SKUReserve,
				ResourceID: "nonexistent",
			})
			require.Nil(t, err)
		}})
		return fixtureCases
	})
}

func TestAccountPriceStore_CountByResourceIDs(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPrice)

	ctx := context.TODO()

	store := database.NewAccountPriceStoreWithDB(db)

	_, err := store.Create(ctx, database.AccountPrice{
		SkuType:    types.SKUReserve,
		SkuPrice:   100,
		SkuUnit:    1,
		SkuDesc:    "test1",
		ResourceID: fmt.Sprintf(types.CSGHubResourceFmt, types.ProviderTypeServerless, "ns1/model-a"),
		SkuKind:    types.SKUPayAsYouGo,
	})
	require.Nil(t, err)

	_, err = store.Create(ctx, database.AccountPrice{
		SkuType:    types.SKUReserve,
		SkuPrice:   200,
		SkuUnit:    1,
		SkuDesc:    "test2",
		ResourceID: fmt.Sprintf(types.CSGHubResourceFmt, types.ProviderTypeInference, "ns1/model-a"),
		SkuKind:    types.SKUPayAsYouGo,
	})
	require.Nil(t, err)

	_, err = store.Create(ctx, database.AccountPrice{
		SkuType:    types.SKUReserve,
		SkuPrice:   300,
		SkuUnit:    1,
		SkuDesc:    "test3",
		ResourceID: fmt.Sprintf(types.CSGHubResourceFmt, types.ProviderTypeServerless, "ns2/other"),
		SkuKind:    types.SKUPayAsYouGo,
	})
	require.Nil(t, err)

	// Match both serverless and inference for model-a: 2 prices
	count, err := store.CountByResourceIDs(ctx, []string{
		fmt.Sprintf(types.CSGHubResourceFmt, types.ProviderTypeServerless, "ns1/model-a"),
		fmt.Sprintf(types.CSGHubResourceFmt, types.ProviderTypeInference, "ns1/model-a"),
	})
	require.Nil(t, err)
	require.Equal(t, 2, count)

	// Only serverless for other: 1 price
	count, err = store.CountByResourceIDs(ctx, []string{
		fmt.Sprintf(types.CSGHubResourceFmt, types.ProviderTypeServerless, "ns2/other"),
	})
	require.Nil(t, err)
	require.Equal(t, 1, count)

	// No match
	count, err = store.CountByResourceIDs(ctx, []string{
		fmt.Sprintf(types.CSGHubResourceFmt, types.ProviderTypeServerless, "ns1/nonexistent"),
	})
	require.Nil(t, err)
	require.Equal(t, 0, count)
}

func TestAccountPriceStore_Create_UpstreamCostResolutionTiersCoexist(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountPrice)

	ctx := context.TODO()

	store := database.NewAccountPriceStoreWithDB(db)
	newCost := func(resolution string, price int64) database.AccountPrice {
		return database.AccountPrice{
			SkuType:     types.SKUUpstreamCost,
			SkuKind:     types.SKUCompletionMultiModal,
			SkuUnitType: types.UnitCount,
			ResourceID:  "upstream://36",
			Resolution:  resolution,
			SkuPrice:    price,
			SkuUnit:     1,
			SkuDesc:     "tier",
			SkuStatus:   types.SkuStatusEnabled,
		}
	}

	// two resolution tiers of the same kind must stay enabled together
	t1, err := store.Create(ctx, newCost("1024", 60))
	require.Nil(t, err)
	t2, err := store.Create(ctx, newCost("2048", 80))
	require.Nil(t, err)

	var tiers []database.AccountPrice
	err = db.Core.NewSelect().Model(&tiers).
		Where("resource_id = ?", "upstream://36").
		Where("sku_status = ?", types.SkuStatusEnabled).
		Scan(ctx)
	require.Nil(t, err)
	require.Len(t, tiers, 2)

	// re-creating a tier versions only that tier
	_, err = store.Create(ctx, newCost("1024", 70))
	require.Nil(t, err)
	t1After := &database.AccountPrice{}
	require.Nil(t, db.Core.NewSelect().Model(t1After).Where("id=?", t1.ID).Scan(ctx))
	require.Equal(t, types.SkuStatusDisabled, t1After.SkuStatus)
	t2After := &database.AccountPrice{}
	require.Nil(t, db.Core.NewSelect().Model(t2After).Where("id=?", t2.ID).Scan(ctx))
	require.Equal(t, types.SkuStatusEnabled, t2After.SkuStatus)
}

// sqlFixturesAccountPrice shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountPrice = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"updateAccountPrices_0aade7c": `UPDATE "account_prices" AS "account_price" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 3) AND (resource_id = 'r1') AND (time_rule_id = 0) AND (sku_status = 1)`,
		"updateAccountPrices_1efc678": `UPDATE "account_prices" AS "account_price" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 3) AND (resource_id = 'r2') AND (time_rule_id = 0) AND (sku_status = 1)`,
		"updateAccountPrices_f167b32": `UPDATE "account_prices" AS "account_price" SET sku_status = 9 WHERE (sku_type = 0) AND (sku_kind = 0) AND (resource_id = '') AND (time_rule_id = 0) AND (sku_status = 1)`,
		"insertAccountPrices_284c3c8": `INSERT INTO "account_prices" ("id", "sku_type", "sku_price", "sku_unit", "sku_desc", "resource_id", "sku_unit_type", "sku_price_currency", "sku_kind", "quota", "sku_price_id", "discount", "use_limit_price", "resolution", "sku_status", "sku_cached_price", "time_rule_id", "created_at", "updated_at") VALUES (DEFAULT, 0, 0, 0, 'sku', '', '', '', 0, '', 0, 0, 0, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "sku_status", "time_rule_id", "created_at", "updated_at"`,
		"updateAccountPrices_c01e4e8": `UPDATE "account_prices" AS "account_price" SET sku_status = 9 WHERE (sku_type = 3) AND (sku_kind = 7) AND (resource_id = 'upstream://36') AND (time_rule_id = 0) AND (sku_status = 1) AND (resolution = '1024')`,
		"insertAccountPrices_c43cf3d": `INSERT INTO "account_prices" ("id", "sku_type", "sku_price", "sku_unit", "sku_desc", "resource_id", "sku_unit_type", "sku_price_currency", "sku_kind", "quota", "sku_price_id", "discount", "use_limit_price", "resolution", "sku_status", "sku_cached_price", "time_rule_id", "created_at", "updated_at") VALUES (DEFAULT, 1, 0, 0, 'a', 'r1', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "time_rule_id", "created_at", "updated_at"`,
		"updateAccountPrices_dbfe79b": `UPDATE "account_prices" AS "account_price" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 1) AND (resource_id = 'r1') AND (time_rule_id = 0) AND (sku_status = 1)`,
		"updateAccountPrices_d7cfc2a": `UPDATE "account_prices" AS "account_price" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 1) AND (resource_id = 'r2') AND (time_rule_id = 0) AND (sku_status = 1)`,
	},
	Columns: map[string][]string{
		"accountPricesFields_a3a9d9b": {"id", "sku_type", "sku_price", "sku_unit", "sku_desc", "resource_id", "sku_unit_type", "sku_price_currency", "sku_kind", "quota", "sku_price_id", "discount", "use_limit_price", "resolution", "sku_status", "sku_cached_price", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAccountPriceStore_BatchCreate/disable_old_enabled_prices_and_keep_latest": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_0aade7c"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'old_1', 'r1', '', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[12,{"time":"2026-11-04T17:38:09.672659Z"},{"time":"2026-11-04T17:38:09.672659Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateAccountPrices_0aade7c"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'old_2', 'r1', '', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[13,{"time":"2026-11-04T17:38:09.672659Z"},{"time":"2026-11-04T17:38:09.672659Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_1efc678"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'old_3', 'r2', '', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[14,{"time":"2026-11-04T17:38:09.672659Z"},{"time":"2026-11-04T17:38:09.672659Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateAccountPrices_0aade7c"},
{"affected":1,"sql_ref":"updateAccountPrices_1efc678"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'new_1', 'r1', '', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 1, 0, 0, 'new_2', 'r2', '', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[15,{"time":"2026-11-04T17:38:09.672659Z"},{"time":"2026-11-04T17:38:09.672659Z"}],[16,{"time":"2026-11-04T17:38:09.672659Z"},{"time":"2026-11-04T17:38:09.672659Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=12)","rows":[[12,1,0,0,"old_1","r1","","",3,"",0,{"float":0},0,"",9,0,{"time":"2026-11-04T17:38:09.672659Z"},{"time":"2026-11-04T17:38:09.672659Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=13)","rows":[[13,1,0,0,"old_2","r1","","",3,"",0,{"float":0},0,"",9,0,{"time":"2026-11-04T17:38:09.672659Z"},{"time":"2026-11-04T17:38:09.672659Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=14)","rows":[[14,1,0,0,"old_3","r2","","",3,"",0,{"float":0},0,"",9,0,{"time":"2026-11-04T17:38:09.672659Z"},{"time":"2026-11-04T17:38:09.672659Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_BatchCreate/no_existing_enabled_prices": {
			"default": `[
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 0) AND (sku_kind = 1) AND (resource_id = 'r3') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 0, 0, 'fresh_1', 'r3', '', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[17,{"time":"2026-11-04T17:38:09.672659Z"},{"time":"2026-11-04T17:38:09.672659Z"}]]},
{"tx":"commit"}
]`,
		},
		"TestAccountPriceStore_BatchCreate_Empty": {
			"default": `[
]`,
		},
		"TestAccountPriceStore_CountByResourceIDs": {
			"default": `[
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 0) AND (sku_kind = 1) AND (resource_id = 'csghub://serverless/ns1/model-a') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 100, 1, 'test1', 'csghub://serverless/ns1/model-a', '', '', 1, '', 0, 0, 0, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"sku_status\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","sku_status","created_at","updated_at"],"rows":[[31,1,{"time":"2026-11-04T17:38:09.805338Z"},{"time":"2026-11-04T17:38:09.805338Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 0) AND (sku_kind = 1) AND (resource_id = 'csghub://inference/ns1/model-a') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 200, 1, 'test2', 'csghub://inference/ns1/model-a', '', '', 1, '', 0, 0, 0, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"sku_status\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","sku_status","created_at","updated_at"],"rows":[[32,1,{"time":"2026-11-04T17:38:09.805338Z"},{"time":"2026-11-04T17:38:09.805338Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 0) AND (sku_kind = 1) AND (resource_id = 'csghub://serverless/ns2/other') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 300, 1, 'test3', 'csghub://serverless/ns2/other', '', '', 1, '', 0, 0, 0, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"sku_status\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","sku_status","created_at","updated_at"],"rows":[[33,1,{"time":"2026-11-04T17:38:09.805338Z"},{"time":"2026-11-04T17:38:09.805338Z"}]]},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"account_prices\" AS \"account_price\" WHERE (resource_id IN ('csghub://serverless/ns1/model-a', 'csghub://inference/ns1/model-a'))","columns":["count"],"rows":[[2]]},
{"sql":"SELECT count(*) FROM \"account_prices\" AS \"account_price\" WHERE (resource_id IN ('csghub://serverless/ns2/other'))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT count(*) FROM \"account_prices\" AS \"account_price\" WHERE (resource_id IN ('csghub://serverless/ns1/nonexistent'))","columns":["count"],"rows":[[0]]}
]`,
		},
		"TestAccountPriceStore_Create": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_f167b32"},
{"columns":["id","sku_status","created_at","updated_at"],"rows":[[5,1,{"time":"2026-11-04T17:38:09.520199Z"},{"time":"2026-11-04T17:38:09.520199Z"}]],"sql_ref":"insertAccountPrices_284c3c8"},
{"tx":"commit"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=5)","rows":[[5,0,0,0,"sku","","","",0,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.520199Z"},{"time":"2026-11-04T17:38:09.520199Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_Create_UpstreamCostResolutionTiersCoexist": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_c01e4e8"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 60, 1, 'tier', 'upstream://36', 'count', '', 7, '', 0, 0, 0, '1024', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[34,{"time":"2026-11-04T17:38:09.839913Z"},{"time":"2026-11-04T17:38:09.839913Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 3) AND (sku_kind = 7) AND (resource_id = 'upstream://36') AND (time_rule_id = 0) AND (sku_status = 1) AND (resolution = '2048')","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 80, 1, 'tier', 'upstream://36', 'count', '', 7, '', 0, 0, 0, '2048', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[35,{"time":"2026-11-04T17:38:09.839913Z"},{"time":"2026-11-04T17:38:09.839913Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (resource_id = 'upstream://36') AND (sku_status = 1)","columns_ref":"accountPricesFields_a3a9d9b","rows":[
  [34,3,60,1,"tier","upstream://36","count","",7,"",0,{"float":0},0,"1024",1,0,{"time":"2026-11-04T17:38:09.839913Z"},{"time":"2026-11-04T17:38:09.839913Z"}],
  [35,3,80,1,"tier","upstream://36","count","",7,"",0,{"float":0},0,"2048",1,0,{"time":"2026-11-04T17:38:09.839913Z"},{"time":"2026-11-04T17:38:09.839913Z"}]
]},
{"tx":"begin"},
{"affected":1,"sql_ref":"updateAccountPrices_c01e4e8"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 70, 1, 'tier', 'upstream://36', 'count', '', 7, '', 0, 0, 0, '1024', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[36,{"time":"2026-11-04T17:38:09.839913Z"},{"time":"2026-11-04T17:38:09.839913Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=34)","rows":[[34,3,60,1,"tier","upstream://36","count","",7,"",0,{"float":0},0,"1024",9,0,{"time":"2026-11-04T17:38:09.839913Z"},{"time":"2026-11-04T17:38:09.839913Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=35)","rows":[[35,3,80,1,"tier","upstream://36","count","",7,"",0,{"float":0},0,"2048",1,0,{"time":"2026-11-04T17:38:09.839913Z"},{"time":"2026-11-04T17:38:09.839913Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_Delete": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_f167b32"},
{"columns":["id","sku_status","created_at","updated_at"],"rows":[[7,1,{"time":"2026-11-04T17:38:09.580674Z"},{"time":"2026-11-04T17:38:09.580674Z"}]],"sql_ref":"insertAccountPrices_284c3c8"},
{"tx":"commit"},
{"sql":"DELETE FROM \"account_prices\" AS \"account_price\" WHERE (\"account_price\".\"id\" = 7)","affected":1},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=7)","columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_GetByID": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_f167b32"},
{"columns":["id","sku_status","created_at","updated_at"],"rows":[[8,1,{"time":"2026-11-04T17:38:09.610607Z"},{"time":"2026-11-04T17:38:09.610607Z"}]],"sql_ref":"insertAccountPrices_284c3c8"},
{"tx":"commit"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id = 8)","rows":[[8,0,0,0,"sku","","","",0,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.610607Z"},{"time":"2026-11-04T17:38:09.610607Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_ListBySkuTypeAndKinds/list_by_sku_type_and_multiple_sku_kinds": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_0aade7c"},
{"columns":["id","created_at","updated_at"],"rows":[[18,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]],"sql_ref":"insertAccountPrices_c43cf3d"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_1efc678"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'b', 'r2', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[19,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_dbfe79b"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'c', 'r1', 'u', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[20,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_d7cfc2a"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'd', 'r2', 'u', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[21,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 0) AND (sku_kind = 3) AND (resource_id = 'r1') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 0, 0, 'e', 'r1', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[22,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind IN (3, 1)) AND (time_rule_id = 0) AND (sku_status = 1) ORDER BY \"resource_id\" ASC, \"sku_kind\" ASC, \"created_at\" DESC","columns_ref":"accountPricesFields_a3a9d9b","rows":[[20,1,0,0,"c","r1","u","",1,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}],[18,1,0,0,"a","r1","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}],[21,1,0,0,"d","r2","u","",1,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}],[19,1,0,0,"b","r2","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]}
]`,
		},
		"TestAccountPriceStore_ListBySkuTypeAndKinds/list_by_sku_type_and_single_sku_kind": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_0aade7c"},
{"columns":["id","created_at","updated_at"],"rows":[[18,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]],"sql_ref":"insertAccountPrices_c43cf3d"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_1efc678"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'b', 'r2', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[19,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_dbfe79b"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'c', 'r1', 'u', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[20,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_d7cfc2a"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'd', 'r2', 'u', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[21,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 0) AND (sku_kind = 3) AND (resource_id = 'r1') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 0, 0, 'e', 'r1', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[22,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind IN (3)) AND (time_rule_id = 0) AND (sku_status = 1) ORDER BY \"resource_id\" ASC, \"sku_kind\" ASC, \"created_at\" DESC","columns_ref":"accountPricesFields_a3a9d9b","rows":[[18,1,0,0,"a","r1","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}],[19,1,0,0,"b","r2","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]}
]`,
		},
		"TestAccountPriceStore_ListBySkuTypeAndKinds/list_with_resource_id_filter": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_0aade7c"},
{"columns":["id","created_at","updated_at"],"rows":[[18,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]],"sql_ref":"insertAccountPrices_c43cf3d"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_1efc678"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'b', 'r2', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[19,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_dbfe79b"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'c', 'r1', 'u', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[20,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_d7cfc2a"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'd', 'r2', 'u', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[21,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 0) AND (sku_kind = 3) AND (resource_id = 'r1') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 0, 0, 'e', 'r1', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[22,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind IN (3, 1)) AND (time_rule_id = 0) AND (sku_status = 1) AND (resource_id = 'r1') ORDER BY \"resource_id\" ASC, \"sku_kind\" ASC, \"created_at\" DESC","columns_ref":"accountPricesFields_a3a9d9b","rows":[[20,1,0,0,"c","r1","u","",1,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}],[18,1,0,0,"a","r1","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]}
]`,
		},
		"TestAccountPriceStore_ListBySkuTypeAndKinds/list_by_different_sku_type": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_0aade7c"},
{"columns":["id","created_at","updated_at"],"rows":[[18,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]],"sql_ref":"insertAccountPrices_c43cf3d"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_1efc678"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'b', 'r2', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[19,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_dbfe79b"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'c', 'r1', 'u', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[20,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_d7cfc2a"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'd', 'r2', 'u', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[21,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 0) AND (sku_kind = 3) AND (resource_id = 'r1') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 0, 0, 'e', 'r1', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[22,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 0) AND (sku_kind IN (3)) AND (time_rule_id = 0) AND (sku_status = 1) ORDER BY \"resource_id\" ASC, \"sku_kind\" ASC, \"created_at\" DESC","rows":[[22,0,0,0,"e","r1","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_ListBySkuTypeAndKinds/list_with_non-existent_resource_id": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_0aade7c"},
{"columns":["id","created_at","updated_at"],"rows":[[18,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]],"sql_ref":"insertAccountPrices_c43cf3d"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_1efc678"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'b', 'r2', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[19,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_dbfe79b"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'c', 'r1', 'u', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[20,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_d7cfc2a"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'd', 'r2', 'u', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[21,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 0) AND (sku_kind = 3) AND (resource_id = 'r1') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 0, 0, 'e', 'r1', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[22,{"time":"2026-11-04T17:38:09.73328Z"},{"time":"2026-11-04T17:38:09.73328Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind IN (3)) AND (time_rule_id = 0) AND (sku_status = 1) AND (resource_id = 'non_existent') ORDER BY \"resource_id\" ASC, \"sku_kind\" ASC, \"created_at\" DESC","columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_ListBySkuType_WithSort": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_0aade7c"},
{"columns":["id","created_at","updated_at"],"rows":[[9,{"time":"2026-11-04T17:38:09.640793Z"},{"time":"2026-11-04T17:38:09.640793Z"}]],"sql_ref":"insertAccountPrices_c43cf3d"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 3) AND (resource_id = 'r3') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'b', 'r3', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[10,{"time":"2026-11-04T17:38:09.640793Z"},{"time":"2026-11-04T17:38:09.640793Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_1efc678"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'c', 'r2', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[11,{"time":"2026-11-04T17:38:09.640793Z"},{"time":"2026-11-04T17:38:09.640793Z"}]]},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1)","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) ORDER BY \"sku_type\" ASC, \"sku_kind\" ASC, \"resource_id\" DESC, \"sku_unit_type\" ASC, \"sku_status\" ASC, \"created_at\" DESC LIMIT 10","columns_ref":"accountPricesFields_a3a9d9b","rows":[
  [10,1,0,0,"b","r3","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.640793Z"},{"time":"2026-11-04T17:38:09.640793Z"}],
  [11,1,0,0,"c","r2","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.640793Z"},{"time":"2026-11-04T17:38:09.640793Z"}],
  [9,1,0,0,"a","r1","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.640793Z"},{"time":"2026-11-04T17:38:09.640793Z"}]
]}
]`,
		},
		"TestAccountPriceStore_OffLineBySkuTypeAndResourceID/disable_enabled_prices_matching_sku_type_and_resource_id": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_dbfe79b"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'price_1', 'r1', '', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[23,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 4) AND (resource_id = 'r1') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'price_2', 'r1', '', '', 4, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[24,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]]},
{"tx":"commit"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (resource_id = 'r1') AND (sku_status = 1)","affected":2},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=23)","rows":[[23,1,0,0,"price_1","r1","","",1,"",0,{"float":0},0,"",9,0,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=24)","rows":[[24,1,0,0,"price_2","r1","","",4,"",0,{"float":0},0,"",9,0,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_OffLineBySkuTypeAndResourceID/do_not_affect_prices_with_different_sku_type": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_d7cfc2a"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'csghub_price', 'r2', '', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[25,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 0) AND (sku_kind = 1) AND (resource_id = 'r2') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 0, 0, 'reserve_price', 'r2', '', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[26,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]]},
{"tx":"commit"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (resource_id = 'r2') AND (sku_status = 1)","affected":1},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=25)","rows":[[25,1,0,0,"csghub_price","r2","","",1,"",0,{"float":0},0,"",9,0,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=26)","rows":[[26,0,0,0,"reserve_price","r2","","",1,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_OffLineBySkuTypeAndResourceID/do_not_affect_prices_with_different_resource_id": {
			"default": `[
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 1) AND (resource_id = 'r3') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'target_price', 'r3', '', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[27,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 1) AND (resource_id = 'r4') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'other_price', 'r4', '', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[28,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]]},
{"tx":"commit"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (resource_id = 'r3') AND (sku_status = 1)","affected":1},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=27)","rows":[[27,1,0,0,"target_price","r3","","",1,"",0,{"float":0},0,"",9,0,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=28)","rows":[[28,1,0,0,"other_price","r4","","",1,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_OffLineBySkuTypeAndResourceID/do_not_affect_already_disabled_prices": {
			"default": `[
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 1) AND (resource_id = 'r5') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'enabled_price', 'r5', '', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[29,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]]},
{"tx":"commit"},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'already_disabled', 'r5', '', '', 1, '', 0, 0, 0, '', 9, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[30,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]]},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 1) AND (resource_id = 'r5') AND (sku_status = 1)","affected":1},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=29)","rows":[[29,1,0,0,"enabled_price","r5","","",1,"",0,{"float":0},0,"",9,0,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=30)","rows":[[30,1,0,0,"already_disabled","r5","","",1,"",0,{"float":0},0,"",9,0,{"time":"2026-11-04T17:38:09.769972Z"},{"time":"2026-11-04T17:38:09.769972Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_OffLineBySkuTypeAndResourceID/no_matching_enabled_prices_does_not_return_error": {
			"default": `[
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 0) AND (resource_id = 'nonexistent') AND (sku_status = 1)","affected":0}
]`,
		},
		"TestAccountPriceStore_Update": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_f167b32"},
{"columns":["id","sku_status","created_at","updated_at"],"rows":[[6,1,{"time":"2026-11-04T17:38:09.550637Z"},{"time":"2026-11-04T17:38:09.550637Z"}]],"sql_ref":"insertAccountPrices_284c3c8"},
{"tx":"commit"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET \"sku_type\" = 0, \"sku_price\" = 0, \"sku_unit\" = 0, \"sku_desc\" = 'new_sku', \"resource_id\" = '', \"sku_unit_type\" = '', \"sku_price_currency\" = '', \"sku_kind\" = 0, \"quota\" = '', \"sku_price_id\" = 0, \"discount\" = 0, \"use_limit_price\" = 0, \"resolution\" = '', \"sku_status\" = 1, \"sku_cached_price\" = 0, \"time_rule_id\" = 0, \"updated_at\" = '{{timestamp}}' WHERE (\"account_price\".\"id\" = 6)","affected":1},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id=6)","rows":[[6,0,0,0,"new_sku","","","",0,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:09.550637Z"},{"time":"2026-11-04T17:38:09.553191Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_GetLatestByTime": {
			"default": `[
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'a', 'r', 'u', '', 3, '', 0, 0, 0, 'low', 1, 0, DEFAULT, '{{timestamp}}', DEFAULT) RETURNING \"id\", \"time_rule_id\", \"updated_at\"","columns":["id","updated_at"],"rows":[[4,{"time":"2026-11-04T17:18:37.220753Z"}]]},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 0, 0, 'b', 'r', 'u', '', 3, '', 0, 0, 0, 'low', 1, 0, DEFAULT, '{{timestamp}}', DEFAULT) RETURNING \"id\", \"time_rule_id\", \"updated_at\"","columns":["id","updated_at"],"rows":[[5,{"time":"2026-11-04T17:18:37.220753Z"}]]},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'c', 'r', 'u', '', 3, '', 0, 0, 0, 'low', 1, 0, DEFAULT, '{{timestamp}}', DEFAULT) RETURNING \"id\", \"time_rule_id\", \"updated_at\"","columns":["id","updated_at"],"rows":[[6,{"time":"2026-11-04T17:18:37.220753Z"}]]},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'd', 'r', 'u', '', 2, '', 0, 0, 0, 'low', 1, 0, DEFAULT, '{{timestamp}}', DEFAULT) RETURNING \"id\", \"time_rule_id\", \"updated_at\"","columns":["id","updated_at"],"rows":[[7,{"time":"2026-11-04T17:18:37.220753Z"}]]},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'e', 'r', 'u', '', 3, '', 0, 0, 0, 'low', 1, 0, DEFAULT, '{{timestamp}}', DEFAULT) RETURNING \"id\", \"time_rule_id\", \"updated_at\"","columns":["id","updated_at"],"rows":[[8,{"time":"2026-11-04T17:18:37.220753Z"}]]},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind = 3) AND (resource_id = 'r') AND (sku_unit_type IN ('u')) AND (created_at <= '{{timestamp}}') AND (time_rule_id = 0) AND (sku_status = 1) ORDER BY \"created_at\" DESC LIMIT 1","rows":[[6,1,0,0,"c","r","u","",3,"",0,{"float":0},0,"low",1,0,{"time":"2026-11-04T19:18:37.221641Z"},{"time":"2026-11-04T17:18:37.220753Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
		"TestAccountPriceStore_ListByIds": {
			"default": `[
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 100, 10, 'sku1', 'resource1', 'unit1', 'USD', 1, 'quota1', 1, 0, 0, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"sku_status\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","sku_status","created_at","updated_at"],"rows":[[15,1,{"time":"2026-11-04T17:18:37.291865Z"},{"time":"2026-11-04T17:18:37.291865Z"}]]},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 200, 20, 'sku2', 'resource2', 'unit2', 'EUR', 2, 'quota2', 2, 0, 0, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"sku_status\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","sku_status","created_at","updated_at"],"rows":[[16,1,{"time":"2026-11-04T17:18:37.291865Z"},{"time":"2026-11-04T17:18:37.291865Z"}]]},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id IN (15, 16))","columns_ref":"accountPricesFields_a3a9d9b","rows":[
  [15,1,100,10,"sku1","resource1","unit1","USD",1,"quota1",1,{"float":0},0,"",1,0,{"time":"2026-11-04T17:18:37.291865Z"},{"time":"2026-11-04T17:18:37.291865Z"}],
  [16,2,200,20,"sku2","resource2","unit2","EUR",2,"quota2",2,{"float":0},0,"",1,0,{"time":"2026-11-04T17:18:37.291865Z"},{"time":"2026-11-04T17:18:37.291865Z"}]
]}
]`,
		},
		"TestAccountPriceStore_ListBySkuType": {
			"default": `[
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'a', 'r', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[9,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}]]},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'b', 'c', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[10,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}]]},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'c', 'r', 'u', '', 1, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[11,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}]]},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'd', 'r', 'u', '', 1, '', 0, 0, 0, '', 9, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[12,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}]]},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 0, 0, 'e', 'r', 'u', '', 1, '', 0, 0, 0, '', 9, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[13,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}]]},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 0, 0, 'f', 'r', 'u', '', 3, '', 0, 0, 0, '', 1, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[14,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}]]},
{"sql":"SELECT count(*) FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_status = 1)","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_status = 1) ORDER BY \"sku_type\" ASC, \"sku_kind\" ASC, \"resource_id\" ASC, \"sku_unit_type\" ASC, \"sku_status\" ASC, \"created_at\" DESC LIMIT 10","columns_ref":"accountPricesFields_a3a9d9b","rows":[
  [11,1,0,0,"c","r","u","",1,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}],
  [10,1,0,0,"b","c","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}],
  [9,1,0,0,"a","r","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}]
]},
{"sql":"SELECT count(*) FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind = 3) AND (sku_status = 1)","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind = 3) AND (sku_status = 1) ORDER BY \"sku_type\" ASC, \"sku_kind\" ASC, \"resource_id\" ASC, \"sku_unit_type\" ASC, \"sku_status\" ASC, \"created_at\" DESC LIMIT 10","columns_ref":"accountPricesFields_a3a9d9b","rows":[
  [10,1,0,0,"b","c","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}],
  [9,1,0,0,"a","r","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}]
]},
{"sql":"SELECT count(*) FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind = 3) AND (resource_id IN ('r')) AND (sku_status = 1)","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 1) AND (sku_kind = 3) AND (resource_id IN ('r')) AND (sku_status = 1) ORDER BY \"sku_type\" ASC, \"sku_kind\" ASC, \"resource_id\" ASC, \"sku_unit_type\" ASC, \"sku_status\" ASC, \"created_at\" DESC LIMIT 10","rows":[[9,1,0,0,"a","r","u","",3,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:18:37.254705Z"},{"time":"2026-11-04T17:18:37.254705Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"}
]`,
		},
	},
})

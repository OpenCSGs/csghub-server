package database_test

import (
	"context"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

func TestOrganizationVerifyStore(t *testing.T) {
	db := newFixtureStoreDB(t, sqlFixturesOrganizationVerify)

	setOrgStoreTestDB(t, db)
	ctx := context.TODO()

	store := database.NewOrganizationVerifyStoreWithDB(db)

	orgStore := database.NewOrgStore(false, nil)
	err := orgStore.Create(ctx, &database.Organization{
		Name:     "verify_test_org",
		Nickname: "verify_test_nick",
	}, &database.Namespace{Path: "verify_test_org"})
	require.Nil(t, err)

	org := &database.Organization{}
	err = db.Core.NewSelect().Model(org).Where("name = ?", "verify_test_nick").Scan(ctx)
	require.Nil(t, err)

	orgVerify := &database.OrganizationVerify{
		Name:               org.Name,
		CompanyName:        "Test Co., Ltd",
		UnifiedCreditCode:  "91350211MA2Y7XYZW1",
		Username:           "verifier",
		ContactName:        "Test Person",
		ContactEmail:       "test@example.com",
		BusinessLicenseImg: "http://example.com/license.jpg",
		Status:             "pending",
	}

	created, err := store.CreateOrganizationVerify(ctx, orgVerify)
	require.Nil(t, err)
	require.Equal(t, "Test Co., Ltd", created.CompanyName)
	require.Equal(t, types.VerifyStatusPending, created.Status)

	updated, err := store.UpdateOrganizationVerify(ctx, created.ID, types.VerifyStatusApproved, "All good")
	require.Nil(t, err)
	require.Equal(t, types.VerifyStatusApproved, updated.Status)
	require.Equal(t, "All good", updated.Reason)

	err = orgStore.UpdateVerifyStatus(ctx, org.Name, types.VerifyStatusApproved)
	require.Nil(t, err)

	fetched, err := store.GetOrganizationVerify(ctx, org.Name)
	require.Nil(t, err)
	require.Equal(t, types.VerifyStatusApproved, fetched.Status)
	require.Equal(t, "All good", fetched.Reason)
}

// sqlFixturesOrganizationVerify shares exact SQL and columns and decodes only the selected test.
var sqlFixturesOrganizationVerify = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Columns: map[string][]string{
		"organizationVerifiesFields_9e04382": {"id", "path", "company_name", "unified_credit_code", "username", "contact_name", "contact_email", "business_license_img", "status", "reason", "user_uuid", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestOrganizationVerifyStore": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'verify_test_nick', 'verify_test_org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '00000000-0000-0000-0000-000000000000', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","verify_status","deleted_at","created_at","updated_at"],"rows":[[23,"none",null,{"time":"2026-11-04T17:38:18.522682Z"},{"time":"2026-11-04T17:38:18.522682Z"}]]},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'verify_test_org', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[27,null,null,{"time":"2026-11-04T17:38:18.522682Z"},{"time":"2026-11-04T17:38:18.522682Z"}]]},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'verify_test_nick', \"path\" = 'verify_test_org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 27, \"verify_status\" = 'none', \"uuid\" = '00000000-0000-0000-0000-000000000000', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 23)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (name = 'verify_test_nick') AND \"organization\".\"deleted_at\" IS NULL","columns":["id","name","path","git_path","description","user_id","homepage","logo","verified","org_type","is_root","is_hierarchical","namespace_id","verify_status","uuid","deleted_at","created_at","updated_at"],"rows":[[23,"verify_test_nick","verify_test_org","","",0,"","",false,"",true,false,27,"none",{"text":"00000000-0000-0000-0000-000000000000"},null,{"time":"2026-11-04T17:38:18.522682Z"},{"time":"2026-11-04T17:38:18.52479Z"}]]},
{"sql":"INSERT INTO \"organization_verifies\" AS \"organization_verify\" (\"id\", \"path\", \"company_name\", \"unified_credit_code\", \"username\", \"contact_name\", \"contact_email\", \"business_license_img\", \"status\", \"reason\", \"user_uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'verify_test_org', 'Test Co., Ltd', '91350211MA2Y7XYZW1', 'verifier', 'Test Person', 'test@example.com', 'http://example.com/license.jpg', 'pending', DEFAULT, '', DEFAULT, DEFAULT) ON CONFLICT (path) DO UPDATE SET company_name = EXCLUDED.company_name, unified_credit_code = EXCLUDED.unified_credit_code, username = EXCLUDED.username, contact_name = EXCLUDED.contact_name, contact_email = EXCLUDED.contact_email, business_license_img = EXCLUDED.business_license_img, status = EXCLUDED.status, reason = EXCLUDED.reason, user_uuid = EXCLUDED.user_uuid RETURNING \"id\", \"reason\", \"created_at\", \"updated_at\"","columns":["id","reason","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-04T17:38:18.522682Z"},{"time":"2026-11-04T17:38:18.522682Z"}]]},
{"sql":"UPDATE \"organization_verifies\" AS \"organization_verify\" SET \"status\" = 'approved', \"reason\" = 'All good' WHERE (\"organization_verify\".\"id\" = 1)","affected":1},
{"sql":"SELECT \"organization_verify\".\"id\", \"organization_verify\".\"path\", \"organization_verify\".\"company_name\", \"organization_verify\".\"unified_credit_code\", \"organization_verify\".\"username\", \"organization_verify\".\"contact_name\", \"organization_verify\".\"contact_email\", \"organization_verify\".\"business_license_img\", \"organization_verify\".\"status\", \"organization_verify\".\"reason\", \"organization_verify\".\"user_uuid\", \"organization_verify\".\"created_at\", \"organization_verify\".\"updated_at\" FROM \"organization_verifies\" AS \"organization_verify\" WHERE (id = 1) LIMIT 1","rows":[[1,"verify_test_org","Test Co., Ltd","91350211MA2Y7XYZW1","verifier","Test Person","test@example.com","http://example.com/license.jpg","approved","All good","",{"time":"2026-11-04T17:38:18.522682Z"},{"time":"2026-11-04T17:38:18.522682Z"}]],"columns_ref":"organizationVerifiesFields_9e04382"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET verify_status = 'approved' WHERE (path = 'verify_test_org') AND (organization.is_hierarchical = FALSE) AND \"organization\".\"deleted_at\" IS NULL","affected":1},
{"sql":"SELECT \"organization_verify\".\"id\", \"organization_verify\".\"path\", \"organization_verify\".\"company_name\", \"organization_verify\".\"unified_credit_code\", \"organization_verify\".\"username\", \"organization_verify\".\"contact_name\", \"organization_verify\".\"contact_email\", \"organization_verify\".\"business_license_img\", \"organization_verify\".\"status\", \"organization_verify\".\"reason\", \"organization_verify\".\"user_uuid\", \"organization_verify\".\"created_at\", \"organization_verify\".\"updated_at\" FROM \"organization_verifies\" AS \"organization_verify\" WHERE (path = 'verify_test_org') LIMIT 1","rows":[[1,"verify_test_org","Test Co., Ltd","91350211MA2Y7XYZW1","verifier","Test Person","test@example.com","http://example.com/license.jpg","approved","All good","",{"time":"2026-11-04T17:38:18.522682Z"},{"time":"2026-11-04T17:38:18.522682Z"}]],"columns_ref":"organizationVerifiesFields_9e04382"}
]`,
		},
	},
})

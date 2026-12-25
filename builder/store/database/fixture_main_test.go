package database_test

import (
	"os"
	"testing"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/testutil"
)

func TestMain(m *testing.M) {
	// Pin the fixture credential key and initialize global config once before any
	// parallel test starts, preventing races on process env vars and global timezone.
	database.EnableSQLFixtureMasterKeyForTest()
	testutil.PinSQLFixtureCredentialsForTestMain()
	if _, err := config.LoadConfig(); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

//go:build !ee && !saas

package router

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func expectMultiSyncRouterAuthDB(_ *testing.T, dbMock sqlmock.Sqlmock, uuid, _ string, isJWT bool) {
	expectMultiSyncCredentialCheck(dbMock, uuid, isJWT)
}

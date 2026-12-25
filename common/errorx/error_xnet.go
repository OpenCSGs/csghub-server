package errorx

import "errors"

// CodeXnetMigrationRequired is returned when a model cannot be switched to XNet
// until the LFS files that affect XNet downloads finish migrating.
const CodeXnetMigrationRequired = "XNET_MIGRATION_REQUIRED"

// ErrXnetMigrationRequired identifies an XNet enable request rejected because
// the model is not ready for XNet downloads yet.
var ErrXnetMigrationRequired = errors.New("current version files have not all been migrated to XNet")

// ErrXnetMigrationRevalidate identifies a completion conflict whose caller must
// revalidate and retry instead of acknowledging the result as final.
var ErrXnetMigrationRevalidate = errors.New("xnet migration state changed; revalidate and retry")

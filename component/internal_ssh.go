package component

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"time"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

const (
	// Shell passes decimal IDs through JSON. Keep all bits exact in a float64.
	shellHandleMin = 1 << 52
	shellHandleTTL = 2 * time.Hour
	shellKeyPrefix = "gitlab_shell:key:"
)

// GetAuthorizedKeys issues an expiring Shell handle after matching the public key.
func (c *internalComponentImpl) GetAuthorizedKeys(ctx context.Context, key string) (*types.AuthorizedSSHKey, error) {
	fingerprint, err := common.CalculateAuthorizedSSHKeyFingerprint(key)
	if err != nil {
		return nil, errorx.ErrForbidden
	}
	sshKey, err := c.sshKeyStore.FindByFingerpringSHA256(ctx, fingerprint)
	if err != nil || sshKey == nil || sshKey.User == nil || sshKey.User.LoginFrozen {
		return nil, errorx.ErrForbidden
	}
	if err := checkUserAccountStatus(sshKey.User); err != nil {
		return nil, err
	}
	if sshKey.ID <= 0 || sshKey.User.UUID == "" || c.shellKeys == nil {
		return nil, errorx.ErrForbidden
	}
	binding := strconv.FormatInt(sshKey.ID, 10) + ":" + sshKey.User.UUID
	for range 3 {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, err
		}
		id := int64(binary.BigEndian.Uint64(random[:])&(shellHandleMin-1)) + shellHandleMin
		created, err := c.shellKeys.SetNX(ctx, shellKeyPrefix+strconv.FormatInt(id, 10), binding, shellHandleTTL)
		if err != nil {
			return nil, errors.New("cannot store SSH key handle")
		}
		if created {
			return &types.AuthorizedSSHKey{ID: id, Key: sshKey.Content}, nil
		}
	}
	return nil, errors.New("cannot allocate SSH key handle")
}

// A Shell callback uses the opaque handle on the wire and the stored ID for the LFS binding.
type shellKey struct {
	*database.SSHKey
	handle int64
}

// resolveShellKey rechecks the stored key and its owner on each Shell callback.
// A missing binding never falls back to a database primary key.
func (c *internalComponentImpl) resolveShellKey(ctx context.Context, handle string) (*shellKey, error) {
	id, err := strconv.ParseInt(handle, 10, 64)
	if err != nil || id < shellHandleMin || id >= 2*shellHandleMin || c.shellKeys == nil {
		return nil, errorx.ErrForbidden
	}
	binding, err := c.shellKeys.Get(ctx, shellKeyPrefix+handle)
	if err != nil {
		return nil, errorx.ErrForbidden
	}
	key, uuid, ok := strings.Cut(binding, ":")
	keyID, err := strconv.ParseInt(key, 10, 64)
	if !ok || err != nil || keyID <= 0 || uuid == "" {
		return nil, errorx.ErrForbidden
	}
	sshKey, err := c.sshKeyStore.FindByID(ctx, keyID)
	if err != nil || sshKey == nil || sshKey.ID != keyID || sshKey.User == nil ||
		sshKey.User.UUID != uuid || sshKey.User.LoginFrozen {
		return nil, errorx.ErrForbidden
	}
	if err := checkUserAccountStatus(sshKey.User); err != nil {
		return nil, err
	}
	return &shellKey{SSHKey: sshKey, handle: id}, nil
}

package gitaly

import (
	"bytes"
	"context"
	"crypto/sha1" // #nosec G505 -- required by SHA-1 Git object format
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"gitlab.com/gitlab-org/gitaly/v16/streamio"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/common/commitsession"
)

func publishHookID(userID int64, legacy bool) string {
	if legacy {
		return "user-" + commitsession.PublishHookUserID
	}
	return "user-" + commitsession.PublishHookUserID + strconv.FormatInt(userID, 10)
}

// Unlike UpdateReferences, receive-pack runs the repository's pre- and post-receive hooks.
func (c *Client) publishStagedCommit(ctx context.Context, path string, req gitserver.FFBranchReq) error {
	if req.UserID <= 0 {
		return errors.New("missing commit session publisher")
	}
	data, err := atomicPublishRequest(req)
	if err != nil {
		return err
	}
	stream, err := c.smartHttpClient.PostReceivePack(ctx)
	if err != nil {
		return err
	}
	repo := fmt.Sprintf("%ss/%s/%s", req.RepoType, req.Namespace, req.Name)
	if err := stream.Send(&gitalypb.PostReceivePackRequest{
		Repository:       &gitalypb.Repository{RelativePath: path, StorageName: c.config.GitalyServer.Storage, GlRepository: repo},
		GlId:             publishHookID(req.UserID, c.config.Git.CommitSessionLegacyPublishID),
		GlRepository:     repo,
		GlUsername:       req.Username,
		GitConfigOptions: []string{"receive.advertiseAtomic=true"},
	}); err != nil {
		return err
	}
	if err := stream.Send(&gitalypb.PostReceivePackRequest{Data: data}); err != nil {
		return err
	}
	if err := stream.CloseSend(); err != nil {
		return err
	}
	reader := streamio.NewReader(func() ([]byte, error) {
		resp, err := stream.Recv()
		return resp.GetData(), err
	})
	err = atomicPublishStatus(reader, req)
	// receive-pack sends its report before running post-receive. Let Gitaly
	// finish its hooks before closing the RPC, including after a rejection.
	_, _ = io.Copy(io.Discard, reader)
	return err
}

// The three objects already exist in this repository. receive-pack nevertheless
// expects a valid pack header and its digest after a non-deletion command.
func atomicPublishRequest(req gitserver.FFBranchReq) ([]byte, error) {
	n := len(req.CommitID)
	if n != 40 && n != 64 {
		return nil, errors.New("invalid Git object hash length")
	}
	zeros := strings.Repeat("0", n)
	for _, oid := range []string{req.CommitID, req.ExpectedOldOid, req.StagingTip} {
		if _, err := hex.DecodeString(oid); err != nil || len(oid) != n || oid == zeros {
			return nil, errors.New("invalid object ID for atomic publication")
		}
	}
	if req.Branch == req.StagingBranch || req.Branch == req.ResultBranch || req.StagingBranch == req.ResultBranch {
		return nil, errors.New("duplicate publication branch")
	}
	for _, ref := range []string{req.Branch, req.StagingBranch, req.ResultBranch} {
		if ref == "" || len(ref) > 4096 || strings.ContainsAny(ref, " \t\n\r\x00") {
			return nil, errors.New("invalid branch in atomic publication")
		}
	}
	var buf bytes.Buffer
	writePacket := func(s string) {
		_, _ = fmt.Fprintf(&buf, "%04x%s", len(s)+4, s)
	}
	caps := "report-status atomic"
	if n == 64 {
		caps += " object-format=sha256"
	}
	writePacket(req.ExpectedOldOid + " " + req.CommitID + " refs/heads/" + req.Branch + "\x00" + caps + "\n")
	writePacket(req.StagingTip + " " + zeros + " refs/heads/" + req.StagingBranch + "\n")
	writePacket(zeros + " " + req.CommitID + " refs/heads/" + req.ResultBranch + "\n")
	buf.WriteString("0000")
	pack := []byte("PACK\x00\x00\x00\x02\x00\x00\x00\x00")
	buf.Write(pack)
	if n == 40 {
		digest := sha1.Sum(pack)
		buf.Write(digest[:])
	} else {
		digest := sha256.Sum256(pack)
		buf.Write(digest[:])
	}
	return buf.Bytes(), nil
}

// report-status sends one unpack result followed by one result per command.
// A complete report and flush acknowledge the ref transaction.
func atomicPublishStatus(r io.Reader, req gitserver.FFBranchReq) error {
	unpack, err := readStatusPacket(r)
	if err != nil {
		return err
	}
	if unpack != "unpack ok" {
		return fmt.Errorf("receive-pack unpack status: %q", unpack)
	}
	expected := map[string]bool{"refs/heads/" + req.Branch: true, "refs/heads/" + req.StagingBranch: true, "refs/heads/" + req.ResultBranch: true}
	var failure error
	for len(expected) > 0 {
		line, err := readStatusPacket(r)
		if err != nil {
			return err
		}
		state, rest, _ := strings.Cut(line, " ")
		ref, reason, _ := strings.Cut(rest, " ")
		if !expected[ref] {
			return fmt.Errorf("unexpected receive-pack status: %q", line)
		}
		delete(expected, ref)
		switch {
		case state == "ok" && reason == "":
		case state == "ng" && strings.Contains(reason, "hook declined"):
			failure = fmt.Errorf("%w: %s", gitserver.ErrPreReceiveRejected, reason)
		case state == "ng" && (reason == "atomic transaction failed" || reason == "failed to update ref"):
			if failure == nil {
				failure = fmt.Errorf("%w: %s", gitserver.ErrBranchUpdateConflict, reason)
			}
		default:
			return fmt.Errorf("receive-pack: %s", line)
		}
	}
	var flush [4]byte
	if _, err := io.ReadFull(r, flush[:]); err != nil {
		return err
	}
	if string(flush[:]) != "0000" {
		return errors.New("missing receive-pack flush")
	}
	return failure
}

func readStatusPacket(r io.Reader) (string, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return "", err
	}
	size, err := strconv.ParseUint(string(header[:]), 16, 16)
	if err != nil || size < 5 {
		return "", fmt.Errorf("invalid receive-pack packet size %q", header)
	}
	data := make([]byte, size-4)
	if _, err := io.ReadFull(r, data); err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(data), "\n"), nil
}

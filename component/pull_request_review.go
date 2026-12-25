package component

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// ErrPullRequestReviewAnchorStale means a comment points at a line that is no
// longer part of the pull request diff.
var ErrPullRequestReviewAnchorStale = errors.New("review comment line no longer exists in the pull request diff")

var ErrPullRequestVersionChanged = errors.New("pull request version changed or missing; review the latest diff before submitting")

var pullRequestHunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// reviewSnippetContext is the number of lines shown above and below a review
// comment in the discussion timeline.
const reviewSnippetContext = 5

// reviewAnchor identifies one commentable line in a unified diff.
type reviewAnchor struct {
	path string
	side types.PullRequestCommentSide
	line int
}

type parsedDiffLine struct {
	oldLine int
	newLine int
	content string
	kind    types.PullRequestCommentLineType
}

type parsedPatch struct {
	lines   []parsedDiffLine
	anchors map[reviewAnchor]int
}

func (c *pullRequestComponentImpl) ListPullRequestReviewComments(ctx context.Context, req types.ListPullRequestReviewCommentsReq) ([]types.PullRequestReviewComment, int, error) {
	repo, pr, err := c.pullRequestAndRepo(ctx, req.GetPullRequestReq, rebac.RepositoryCanRead)
	if err != nil {
		return nil, 0, err
	}
	per, page := normalizePerPage(req.Per, req.Page)
	comments, total, err := c.pullRequestStore.ListReviewComments(ctx, pr.ID, per, page)
	if err != nil {
		return nil, 0, err
	}
	ids := make([]int64, 0, len(comments))
	paths := make([]string, 0, len(comments))
	for _, comment := range comments {
		ids = append(ids, comment.UserID)
		paths = append(paths, comment.FilePath)
	}
	users, err := c.loadUsers(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	patches, version, err := c.diffAnchorIndex(ctx, repo, pr, paths)
	if err != nil {
		// Outdated detection is best effort; a stale diff must not hide comments.
		slog.WarnContext(ctx, "failed to check pull request review comment anchors", slog.Any("error", err))
		patches = nil
	}
	out := make([]types.PullRequestReviewComment, 0, len(comments))
	for _, comment := range comments {
		out = append(out, projectReviewComment(comment, users[comment.UserID], version, patches[comment.FilePath]))
	}
	return out, total, nil
}

func (c *pullRequestComponentImpl) CreatePullRequestReview(ctx context.Context, req types.CreatePullRequestReviewReq) (*types.PullRequestReview, error) {
	if req.CurrentUser == "" {
		return nil, errorx.ErrForbidden
	}
	kind := req.Kind
	if kind == "" {
		kind = types.PullRequestReviewKindComment
	}
	if kind != types.PullRequestReviewKindComment {
		return nil, fmt.Errorf("%w: unsupported review kind", errorx.ErrBadRequest)
	}
	if len(req.Comments) == 0 {
		return nil, fmt.Errorf("%w: at least one comment is required", errorx.ErrBadRequest)
	}
	if len(req.Comments) > 100 {
		return nil, fmt.Errorf("%w: at most 100 comments are allowed", errorx.ErrBadRequest)
	}
	body := strings.TrimSpace(req.Body)
	if utf8.RuneCountInString(body) > 10000 {
		return nil, fmt.Errorf("%w: review body exceeds 10000 characters", errorx.ErrBadRequest)
	}
	normalized, paths, err := normalizeReviewComments(req.Comments)
	if err != nil {
		return nil, err
	}
	repo, pr, err := c.pullRequestAndRepo(ctx, req.GetPullRequestReq, rebac.RepositoryCanRead)
	if err != nil {
		return nil, err
	}
	patches, version, err := c.diffAnchorIndex(ctx, repo, pr, paths)
	if err != nil {
		return nil, err
	}
	if !version.Matches(req.Version) {
		return nil, ErrPullRequestVersionChanged
	}
	for _, item := range normalized {
		parsed := patches[item.FilePath]
		if parsed == nil {
			return nil, ErrPullRequestReviewAnchorStale
		}
		if _, ok := parsed.anchors[reviewAnchor{item.FilePath, item.Side, item.Line}]; !ok {
			return nil, ErrPullRequestReviewAnchorStale
		}
	}
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, err
	}
	review, comments, err := c.pullRequestStore.CreateReview(ctx, database.PullRequestReview{
		PullRequestID: pr.ID, UserID: user.ID, Kind: kind, Body: body, HeadSHA: version.HeadSHA, BaseSHA: version.BaseSHA,
	}, reviewCommentRows(pr.ID, normalized, patches))
	if err != nil {
		return nil, err
	}
	author := &types.PullRequestUser{
		ID: user.ID, Username: user.Username, Nickname: user.NickName, Avatar: user.Avatar,
	}
	out := types.PullRequestReview{
		ID: review.ID, Kind: review.Kind, Body: review.Body, Author: author, CreatedAt: review.CreatedAt,
		Comments: make([]types.PullRequestReviewComment, 0, len(comments)),
	}
	for _, comment := range comments {
		comment.BaseSHA, comment.HeadSHA = version.BaseSHA, version.HeadSHA
		out.Comments = append(out.Comments, projectReviewComment(comment, author, version, patches[comment.FilePath]))
	}
	return &out, nil
}

func normalizeReviewComments(input []types.CreatePullRequestReviewCommentReq) ([]types.CreatePullRequestReviewCommentReq, []string, error) {
	normalized := make([]types.CreatePullRequestReviewCommentReq, 0, len(input))
	paths := make([]string, 0, len(input))
	for _, item := range input {
		item.FilePath = strings.TrimSpace(item.FilePath)
		item.Body = strings.TrimSpace(item.Body)
		if item.FilePath == "" || item.Body == "" || item.Line <= 0 {
			return nil, nil, fmt.Errorf("%w: comment file path, line, and body are required", errorx.ErrBadRequest)
		}
		if item.Side != types.PullRequestCommentSideOld && item.Side != types.PullRequestCommentSideNew {
			return nil, nil, fmt.Errorf("%w: comment side must be old or new", errorx.ErrBadRequest)
		}
		if utf8.RuneCountInString(item.Body) > 10000 {
			return nil, nil, fmt.Errorf("%w: comment exceeds 10000 characters", errorx.ErrBadRequest)
		}
		normalized = append(normalized, item)
		paths = append(paths, item.FilePath)
	}
	return normalized, paths, nil
}

func reviewCommentRows(pullRequestID int64, comments []types.CreatePullRequestReviewCommentReq, patches map[string]*parsedPatch) []database.PullRequestReviewComment {
	rows := make([]database.PullRequestReviewComment, 0, len(comments))
	for _, item := range comments {
		anchor := reviewAnchor{item.FilePath, item.Side, item.Line}
		snippet := ""
		if parsed, ok := patches[item.FilePath]; ok {
			snippet = anchorContent(parsed, anchor)
		}
		rows = append(rows, database.PullRequestReviewComment{
			PullRequestID: pullRequestID, FilePath: item.FilePath, Side: item.Side, Line: item.Line,
			Body: item.Body, CodeSnippet: snippet,
		})
	}
	return rows
}

// diffAnchorIndex returns parsed patches for the requested paths. Paths whose
// patch cannot be parsed are omitted and cannot receive inline comments.
func (c *pullRequestComponentImpl) diffAnchorIndex(ctx context.Context, repo *database.Repository, pr *database.PullRequest, paths []string) (map[string]*parsedPatch, types.PullRequestVersion, error) {
	uniquePaths := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		if path != "" && !seen[path] {
			seen[path] = true
			uniquePaths = append(uniquePaths, path)
		}
	}
	if len(uniquePaths) == 0 {
		return nil, types.PullRequestVersion{}, nil
	}
	left, right, err := c.diffRevisions(ctx, repo, pr)
	if err != nil {
		return nil, types.PullRequestVersion{}, err
	}
	patches, err := c.gitServer.GetFilePatches(ctx, gitserver.GetFilePatchesReq{
		GetDiffStatsReq: gitserver.GetDiffStatsReq{
			ExpectedRepoID: repo.ID, Namespace: repoPathNamespace(repo.Path), Name: repoPathName(repo.Path),
			RepoType: repo.RepositoryType, LeftCommitID: left, RightCommitID: right,
		},
		Paths: uniquePaths,
	})
	if err != nil {
		return nil, types.PullRequestVersion{}, err
	}
	index := make(map[string]*parsedPatch, len(patches))
	for path, patch := range patches {
		if patch.Binary || patch.Truncated || patch.Text == "" {
			continue
		}
		parsed := parsePatch(path, patch.Text)
		if len(parsed.anchors) > 0 {
			index[path] = parsed
		}
	}
	return index, types.PullRequestVersion{BaseSHA: left, HeadSHA: right}, nil
}

func parsePatch(path, patch string) *parsedPatch {
	parsed := &parsedPatch{anchors: make(map[reviewAnchor]int)}
	oldLine, newLine := 0, 0
	inHunk := false
	for _, raw := range strings.Split(patch, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if match := pullRequestHunkHeader.FindStringSubmatch(line); match != nil {
			oldStart, oldErr := strconv.Atoi(match[1])
			newStart, newErr := strconv.Atoi(match[2])
			if oldErr != nil || newErr != nil {
				inHunk = false
				continue
			}
			oldLine, newLine = oldStart, newStart
			inHunk = true
			continue
		}
		if !inHunk {
			continue
		}
		switch {
		case strings.HasPrefix(line, `\`):
			// "\ No newline at end of file" does not advance either side.
		case strings.HasPrefix(line, "+"):
			parsed.lines = append(parsed.lines, parsedDiffLine{
				newLine: newLine, content: line[1:], kind: types.PullRequestCommentLineAdd,
			})
			parsed.anchors[reviewAnchor{path, types.PullRequestCommentSideNew, newLine}] = len(parsed.lines) - 1
			newLine++
		case strings.HasPrefix(line, "-"):
			parsed.lines = append(parsed.lines, parsedDiffLine{
				oldLine: oldLine, content: line[1:], kind: types.PullRequestCommentLineDel,
			})
			parsed.anchors[reviewAnchor{path, types.PullRequestCommentSideOld, oldLine}] = len(parsed.lines) - 1
			oldLine++
		case strings.HasPrefix(line, " "):
			parsed.lines = append(parsed.lines, parsedDiffLine{
				oldLine: oldLine, newLine: newLine, content: line[1:], kind: types.PullRequestCommentLineContext,
			})
			idx := len(parsed.lines) - 1
			parsed.anchors[reviewAnchor{path, types.PullRequestCommentSideNew, newLine}] = idx
			parsed.anchors[reviewAnchor{path, types.PullRequestCommentSideOld, oldLine}] = idx
			oldLine++
			newLine++
		case line == "":
			// Trailing newline from strings.Split; not a diff line.
		default:
			// A non-diff line means this is not a plain unified diff; stop so we
			// do not invent anchors.
			inHunk = false
		}
	}
	return parsed
}

func anchorContent(parsed *parsedPatch, anchor reviewAnchor) string {
	idx, ok := parsed.anchors[anchor]
	if !ok {
		return ""
	}
	return parsed.lines[idx].content
}

// snippetFor returns up to reviewSnippetContext lines above and below the
// anchor, using the line number of the side the comment is attached to.
func snippetFor(parsed *parsedPatch, anchor reviewAnchor) []types.PullRequestReviewCommentLine {
	idx, ok := parsed.anchors[anchor]
	if !ok {
		return nil
	}
	start := max(0, idx-reviewSnippetContext)
	end := min(len(parsed.lines), idx+reviewSnippetContext+1)
	out := make([]types.PullRequestReviewCommentLine, 0, end-start)
	for i := start; i < end; i++ {
		line := parsed.lines[i]
		lineNumber := line.oldLine
		if anchor.side == types.PullRequestCommentSideNew {
			lineNumber = line.newLine
		}
		if lineNumber == 0 {
			if line.oldLine > 0 {
				lineNumber = line.oldLine
			} else {
				lineNumber = line.newLine
			}
		}
		out = append(out, types.PullRequestReviewCommentLine{
			Line: lineNumber, Content: line.content, Type: line.kind, Anchor: i == idx,
		})
	}
	return out
}

func projectReviewComment(comment database.PullRequestReviewComment, author *types.PullRequestUser, version types.PullRequestVersion, patch *parsedPatch) types.PullRequestReviewComment {
	saved := types.PullRequestVersion{BaseSHA: comment.BaseSHA, HeadSHA: comment.HeadSHA}
	result := types.PullRequestReviewComment{
		ID: comment.ID, FilePath: comment.FilePath, Side: comment.Side, Line: comment.Line,
		Body: comment.Body, CodeSnippet: comment.CodeSnippet, Version: saved,
		Author: author, CreatedAt: comment.CreatedAt, Outdated: true,
	}
	if patch == nil || !saved.Matches(version) {
		return result
	}
	anchor := reviewAnchor{comment.FilePath, comment.Side, comment.Line}
	if _, ok := patch.anchors[anchor]; !ok {
		return result
	}
	result.Outdated = false
	result.CodeSnippetLines = snippetFor(patch, anchor)
	if result.CodeSnippet == "" {
		result.CodeSnippet = anchorContent(patch, anchor)
	}
	return result
}

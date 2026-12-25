package router

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/types"
)

// CreateMCPServerRoutes registers business routes with separate permissions for administrator operations.
func CreateMCPServerRoutes(
	apiGroup *gin.RouterGroup,
	middlewareCollection middleware.MiddlewareCollection,
	mcpServerHandler *handler.MCPServerHandler,
	repoCommonHandler *handler.RepoHandler,
	pullRequestHandler *handler.PullRequestHandler) {
	mcpGroup := apiGroup.Group("/mcps")
	mcpGroup.Use(middleware.RepoType(types.MCPServerRepo), middlewareCollection.Repo.RepoExists)
	{
		// mcp server handler functions
		mcpGroup.GET("", mcpServerHandler.Index)
		mcpGroup.GET("/tools", mcpServerHandler.Properties)
		mcpGroup.GET("/:namespace/:name", mcpServerHandler.Show)

		mcpGroup.POST("", middlewareCollection.Auth.NeedLogin, mcpServerHandler.Create)
		mcpGroup.DELETE("/:namespace/:name", middlewareCollection.Auth.NeedLogin, mcpServerHandler.Delete)
		mcpGroup.PUT("/:namespace/:name", middlewareCollection.Auth.NeedLogin, mcpServerHandler.Update)
		mcpGroup.POST("/:namespace/:name/deploys", middlewareCollection.Auth.NeedLogin, mcpServerHandler.Deploy)
	}

	{
		// repo common handler functions
		mcpGroup.GET("/:namespace/:name/all_files", repoCommonHandler.AllFiles)
		mcpGroup.GET("/:namespace/:name/branches", repoCommonHandler.Branches)
		registerProtectedBranchRoutes(mcpGroup, middlewareCollection, repoCommonHandler)
		registerPullRequestRoutes(mcpGroup, middlewareCollection, pullRequestHandler)
		mcpGroup.GET("/:namespace/:name/tags", repoCommonHandler.Tags)
		mcpGroup.POST("/:namespace/:name/transfer", middlewareCollection.Auth.NeedLogin, repoCommonHandler.TransferOwnership)
		mcpGroup.POST("/:namespace/:name/preupload/:revision", repoCommonHandler.Preupload)
		mcpGroup.POST("/:namespace/:name/tags/:category", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateTags)
		mcpGroup.GET("/:namespace/:name/last_commit", repoCommonHandler.LastCommit)
		mcpGroup.GET("/:namespace/:name/commit/:commit_id", repoCommonHandler.CommitWithDiff)
		mcpGroup.POST("/:namespace/:name/commit/:revision", repoCommonHandler.CommitFiles)
		mcpGroup.GET("/:namespace/:name/diff", repoCommonHandler.DiffBetweenTwoCommits)
		mcpGroup.GET("/:namespace/:name/remote_diff", repoCommonHandler.RemoteDiff)
		mcpGroup.GET("/:namespace/:name/tree", repoCommonHandler.Tree)
		mcpGroup.GET("/:namespace/:name/refs/:ref/tree/*path", repoCommonHandler.TreeV2)
		mcpGroup.GET("/:namespace/:name/refs/:ref/remote_tree/*path", repoCommonHandler.RemoteTree)
		mcpGroup.GET("/:namespace/:name/refs/:ref/logs_tree/*path", repoCommonHandler.LogsTree)
		mcpGroup.GET("/:namespace/:name/commits", repoCommonHandler.Commits)
		mcpGroup.POST("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedLogin, repoCommonHandler.CreateFile)
		mcpGroup.GET("/:namespace/:name/raw/*file_path", repoCommonHandler.FileRaw)
		mcpGroup.GET("/:namespace/:name/blob/*file_path", repoCommonHandler.FileInfo)
		mcpGroup.GET("/:namespace/:name/download/*file_path", repoCommonHandler.DownloadFile)
		mcpGroup.GET("/:namespace/:name/resolve/*file_path", repoCommonHandler.ResolveDownload)
		mcpGroup.PUT("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateFile)
		mcpGroup.DELETE("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeleteFile)
		mcpGroup.POST("/:namespace/:name/upload_file", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UploadFile)
		mcpGroup.POST("/:namespace/:name/upload_file/new_branch", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UploadFilesOnNewBranch)
		mcpGroup.GET("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.GetMirror)
		mcpGroup.POST("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.CreateMirror)
		mcpGroup.POST("/:namespace/:name/mirror/sync", middlewareCollection.Auth.NeedLogin, repoCommonHandler.SyncMirror)
		// Get repo size by branch
		mcpGroup.GET("/:namespace/:name/size/:branch", repoCommonHandler.GetRepoSizeByBranch)
	}
}

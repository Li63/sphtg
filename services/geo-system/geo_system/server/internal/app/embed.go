// embed.go 持有从 main 包注入的 SPA embed.FS。
//
// 设计：main 用 //go:embed 嵌入静态资源后调 SetAdminFS / SetPortalFS 注入；
// app 包不直接持有 //go:embed 指令，避免对源码目录布局的强耦合。
package app

import "embed"

var (
	adminFS  embed.FS
	portalFS embed.FS
	agentFS  embed.FS
)

// SetAdminFS 由 main 调用，把 admin-web/dist 注入。
func SetAdminFS(fs embed.FS) { adminFS = fs }

// SetPortalFS 由 main 调用，把 portal-web/dist 注入。
func SetPortalFS(fs embed.FS) { portalFS = fs }

// AdminFS 给 handler 取 admin SPA 静态资源。
func AdminFS() embed.FS { return adminFS }

// PortalFS 给 handler 取 portal SPA 静态资源。
func PortalFS() embed.FS { return portalFS }

// SetAgentFS 由 main 调用，把 agent-web/dist 注入。
func SetAgentFS(fs embed.FS) { agentFS = fs }

// AgentFS 给 handler 取 agent SPA 静态资源。
func AgentFS() embed.FS { return agentFS }

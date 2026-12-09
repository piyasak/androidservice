package auth

// Permission names. Handlers declare exactly one required permission.
const (
	PermRead           = "read"            // fleet, workflows, runs, alerts, usage (read-only)
	PermDeviceOperate  = "device.operate"  // start/stop/restart, app launch/stop/install
	PermDeviceView     = "device.view"     // view-only live stream
	PermDeviceControl  = "device.control"  // remote input, recorder
	PermDeviceManage   = "device.manage"   // create/delete/clone/snapshot devices
	PermWorkflowEdit   = "workflow.edit"   // create/edit/publish workflows, schedules
	PermRunExecute     = "run.execute"     // create/cancel/retry runs, approve steps
	PermWorkerManage   = "worker.manage"   // enrollment tokens, drain, revoke
	PermCatalogManage  = "catalog.manage"  // profiles, images, apps, integrations
	PermSecretManage   = "secret.manage"
	PermAuditRead      = "audit.read"
	PermUserManage     = "user.manage"
	PermBillingManage  = "billing.manage"  // entitlements, settings
	PermAlertManage    = "alert.manage"
	PermAIPropose      = "ai.propose"
)

var roles = map[string][]string{
	"viewer":   {PermRead, PermDeviceView},
	"auditor":  {PermRead, PermDeviceView, PermAuditRead},
	"operator": {PermRead, PermDeviceView, PermDeviceOperate, PermDeviceControl, PermWorkflowEdit, PermRunExecute, PermAlertManage, PermAIPropose},
	"admin": {PermRead, PermDeviceView, PermDeviceOperate, PermDeviceControl, PermDeviceManage, PermWorkflowEdit, PermRunExecute,
		PermWorkerManage, PermCatalogManage, PermSecretManage, PermAlertManage, PermAIPropose, PermAuditRead},
	"owner": {PermRead, PermDeviceView, PermDeviceOperate, PermDeviceControl, PermDeviceManage, PermWorkflowEdit, PermRunExecute,
		PermWorkerManage, PermCatalogManage, PermSecretManage, PermAuditRead, PermUserManage, PermBillingManage, PermAlertManage, PermAIPropose},
}

// ValidRole reports whether r is a known role.
func ValidRole(r string) bool { _, ok := roles[r]; return ok }

// Can reports whether role has permission.
func Can(role, perm string) bool {
	for _, p := range roles[role] {
		if p == perm {
			return true
		}
	}
	return false
}

// Permissions returns the permissions of a role (for the UI to hide/disable controls).
func Permissions(role string) []string { return append([]string(nil), roles[role]...) }

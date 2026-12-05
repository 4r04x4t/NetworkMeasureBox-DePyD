// Code generated from spec/log/components.json by hand until F-07's specgen exists (F-04.md 1.5);
// TestComponentsMatchSpec fails when this table and the file differ. DO NOT EDIT one without the
// other.

package log

// The components of F-04c 3.2 and brief 3.11.8. A Component can only be one of these values: its
// field is unexported, so a Logger, a status publisher or a crash registration with an unknown
// code does not compile (T-C03-86). They are functions, not variables, so no package can change
// what a code means.

// CompNetd is the component netd.
func CompNetd() Component { return Component{code: "netd"} }

// CompProbe is the component probe.
func CompProbe() Component { return Component{code: "probe"} }

// CompSpeed is the component speed.
func CompSpeed() Component { return Component{code: "speed"} }

// CompReport is the component report.
func CompReport() Component { return Component{code: "report"} }

// CompCrash is the component crash.
func CompCrash() Component { return Component{code: "crash"} }

// CompStorage is the component storage.
func CompStorage() Component { return Component{code: "storage"} }

// CompOoni is the component ooni.
func CompOoni() Component { return Component{code: "ooni"} }

// CompUsb is the component usb.
func CompUsb() Component { return Component{code: "usb"} }

// CompConfig is the component config.
func CompConfig() Component { return Component{code: "config"} }

// CompDB is the component db.
func CompDB() Component { return Component{code: "db"} }

// CompLog is the component log.
func CompLog() Component { return Component{code: "log"} }

// CompSecrets is the component secrets.
func CompSecrets() Component { return Component{code: "secrets"} }

// CompOwnaction is the component ownaction.
func CompOwnaction() Component { return Component{code: "ownaction"} }

// CompSetup is the component setup.
func CompSetup() Component { return Component{code: "setup"} }

// CompTasks is the component tasks.
func CompTasks() Component { return Component{code: "tasks"} }

// CompLocation is the component location.
func CompLocation() Component { return Component{code: "location"} }

// CompAdblock is the component adblock.
func CompAdblock() Component { return Component{code: "adblock"} }

// CompVpn is the component vpn.
func CompVpn() Component { return Component{code: "vpn"} }

// CompTailscale is the component tailscale.
func CompTailscale() Component { return Component{code: "tailscale"} }

// CompDyndns is the component dyndns.
func CompDyndns() Component { return Component{code: "dyndns"} }

// CompWifi is the component wifi.
func CompWifi() Component { return Component{code: "wifi"} }

// CompPortal is the component portal.
func CompPortal() Component { return Component{code: "portal"} }

// CompHw is the component hw.
func CompHw() Component { return Component{code: "hw"} }

// CompRemote is the component remote.
func CompRemote() Component { return Component{code: "remote"} }

// CompTools is the component tools.
func CompTools() Component { return Component{code: "tools"} }

// CompWeb is the component web.
func CompWeb() Component { return Component{code: "web"} }

// CompCli is the component cli.
func CompCli() Component { return Component{code: "cli"} }

// CompBot is the component bot.
func CompBot() Component { return Component{code: "bot"} }

// CompCollector is the component collector.
func CompCollector() Component { return Component{code: "collector"} }

// CompCollectorSrv is the component collector_srv.
func CompCollectorSrv() Component { return Component{code: "collector_srv"} }

// CompHeal is the component heal.
func CompHeal() Component { return Component{code: "heal"} }

// CompUpdate is the component update.
func CompUpdate() Component { return Component{code: "update"} }

// CompBackup is the component backup.
func CompBackup() Component { return Component{code: "backup"} }

// CompSandbox is the component sandbox.
func CompSandbox() Component { return Component{code: "sandbox"} }

// CompMaint is the component maint.
func CompMaint() Component { return Component{code: "maint"} }

// CompPriv is the component priv.
func CompPriv() Component { return Component{code: "priv"} }

// CompSelftest is the component selftest.
func CompSelftest() Component { return Component{code: "selftest"} }

// CompNmbd is the component nmbd.
func CompNmbd() Component { return Component{code: "nmbd"} }

// CompInstall is the component install.
func CompInstall() Component { return Component{code: "install"} }

// CompMigrate is the component migrate.
func CompMigrate() Component { return Component{code: "migrate"} }

// componentRows is the registry with the members of B7.
func componentRows() []componentRow {
	return []componentRow{
		{CompNetd(), true, LevelWarn},
		{CompProbe(), true, LevelWarn},
		{CompSpeed(), true, LevelWarn},
		{CompReport(), true, LevelWarn},
		{CompCrash(), false, LevelWarn},
		{CompStorage(), true, LevelWarn},
		{CompOoni(), true, LevelWarn},
		{CompUsb(), true, LevelWarn},
		{CompConfig(), true, LevelWarn},
		{CompDB(), true, LevelWarn},
		{CompLog(), false, LevelWarn},
		{CompSecrets(), true, LevelWarn},
		{CompOwnaction(), true, LevelWarn},
		{CompSetup(), true, LevelWarn},
		{CompTasks(), true, LevelWarn},
		{CompLocation(), true, LevelWarn},
		{CompAdblock(), true, LevelWarn},
		{CompVpn(), true, LevelWarn},
		{CompTailscale(), true, LevelWarn},
		{CompDyndns(), true, LevelWarn},
		{CompWifi(), true, LevelWarn},
		{CompPortal(), true, LevelWarn},
		{CompHw(), true, LevelWarn},
		{CompRemote(), true, LevelWarn},
		{CompTools(), true, LevelWarn},
		{CompWeb(), true, LevelWarn},
		{CompCli(), false, LevelWarn},
		{CompBot(), true, LevelWarn},
		{CompCollector(), true, LevelWarn},
		{CompCollectorSrv(), false, LevelWarn},
		{CompHeal(), true, LevelWarn},
		{CompUpdate(), true, LevelInfo},
		{CompBackup(), true, LevelWarn},
		{CompSandbox(), true, LevelInfo},
		{CompMaint(), true, LevelInfo},
		{CompPriv(), true, LevelWarn},
		{CompSelftest(), true, LevelWarn},
		{CompNmbd(), true, LevelWarn},
		{CompInstall(), false, LevelWarn},
		{CompMigrate(), true, LevelWarn},
	}
}

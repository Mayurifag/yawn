package app

func (a *App) RunForcePush() error {
	if _, err := a.ensureSSHRemote(); err != nil {
		return err
	}
	plan, err := a.preparePush()
	if err != nil || plan == nil {
		return err
	}
	return a.confirmAndPush(plan, true, a.Config.AutoPush && len(plan.RemoteCommits) == 0)
}

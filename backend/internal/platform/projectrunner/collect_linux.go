package projectrunner

func collectHost() (ProbeEvidence, error) {
	e := ProbeEvidence{Platform: LocalPlatform(), ServiceManager: "unavailable"}
	present, err := directoryPresent("/run/systemd/system")
	if err != nil {
		return ProbeEvidence{}, err
	}
	if present {
		e.ServiceManager = "systemd"
	}
	return e, nil
}

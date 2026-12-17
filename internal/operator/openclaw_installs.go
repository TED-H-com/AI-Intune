package operator

import (
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// OpenClawInstallsSchemaVersion is the version of OpenClawInstallsResult.
const OpenClawInstallsSchemaVersion = 1

// OpenClaw install states. An Agent that cannot yet measure the OpenClaw
// install sends an observation without one; that machine is
// OpenClawInstallNotMeasured, not a machine without OpenClaw.
const (
	OpenClawInstallReported    = "reported"
	OpenClawInstallNotMeasured = "not_measured"
	OpenClawInstallNoReport    = "no_report"
)

// OpenClaw release origins: whether the gateway runs from a release AI-Intune
// put in its releases folder.
const (
	OpenClawReleaseAIIntune = "ai_intune"
	OpenClawReleaseOther    = "other"
	OpenClawReleaseUnknown  = "unknown"
)

// OpenClawInstallsResult is the latest OpenClaw observation of every active
// machine, as the Apps > OpenClaw page shows it, with the counts the Apps
// overview shows. Agent-reported text that is empty, too long or holds
// control characters comes back as null rather than as the raw value.
type OpenClawInstallsResult struct {
	SchemaVersion   int                     `json:"schema_version"`
	EvaluatedAt     time.Time               `json:"evaluated_at"`
	ActiveMachines  int                     `json:"active_machines"`
	VersionKnown    int                     `json:"version_known"`
	ManagedReleases int                     `json:"managed_releases"`
	Versions        []OpenClawVersionCount  `json:"versions"`
	Items           []OpenClawInstallRecord `json:"items"`
}

// OpenClawVersionCount is how many active machines last reported one
// OpenClaw version. Machines whose version is unknown are not counted here.
type OpenClawVersionCount struct {
	Version  string `json:"version"`
	Machines int    `json:"machines"`
}

// OpenClawInstallRecord is one active machine. GatewayUnitFound says whether
// the Agent found the openclaw-gateway user unit; it is null unless the state
// is reported. Release is ai_intune when the gateway runs from a release in
// the folder AI-Intune installs releases into, other when it runs from
// somewhere else, and unknown when the observation does not say where it runs
// from.
type OpenClawInstallRecord struct {
	MachineID        string                `json:"machine_id"`
	DisplayName      string                `json:"display_name"`
	Channel          *string               `json:"channel"`
	State            string                `json:"state"`
	GatewayUnitFound *bool                 `json:"gateway_unit_found"`
	Version          *string               `json:"version"`
	Release          string                `json:"release"`
	NodeVersion      *string               `json:"node_version"`
	MeasuredAt       *time.Time            `json:"measured_at"`
	ReceivedAt       *time.Time            `json:"received_at"`
	LastSucceededJob *OpenClawSucceededJob `json:"last_succeeded_job"`
}

// OpenClawSucceededJob is the newest OpenClaw job on the machine that
// succeeded.
type OpenClawSucceededJob struct {
	JobID      string     `json:"job_id"`
	FinishedAt *time.Time `json:"finished_at"`
}

// OpenClawInstalls reads the latest OpenClaw observation of every machine
// that is not retired, in registry order. It is the read behind Apps >
// OpenClaw and the Apps overview counts.
func (s *Service) OpenClawInstalls(evaluatedAt time.Time) (OpenClawInstallsResult, error) {
	machines, err := s.store.ListMachines()
	if err != nil {
		return OpenClawInstallsResult{}, err
	}
	ids := make([]string, 0, len(machines))
	for _, machine := range machines {
		if machine.RetiredAt == nil {
			ids = append(ids, machine.MachineID)
		}
	}
	observations, err := s.store.LatestOpenClawInstallObservations(ids)
	if err != nil {
		return OpenClawInstallsResult{}, err
	}
	result := OpenClawInstallsResult{
		SchemaVersion: OpenClawInstallsSchemaVersion,
		EvaluatedAt:   evaluatedAt.UTC().Truncate(time.Second),
		Versions:      []OpenClawVersionCount{},
		Items:         make([]OpenClawInstallRecord, 0, len(ids)),
	}
	versions := map[string]int{}
	for _, machine := range machines {
		if machine.RetiredAt != nil {
			continue
		}
		record := OpenClawInstallRecord{
			MachineID: machine.MachineID, DisplayName: machine.DisplayName,
			State: OpenClawInstallNoReport, Release: OpenClawReleaseUnknown,
		}
		if machine.Channel != "" {
			channel := machine.Channel
			record.Channel = &channel
		}
		if observation, ok := observations[machine.MachineID]; ok {
			record.State = OpenClawInstallNotMeasured
			record.MeasuredAt = utcTimePointer(observation.MeasuredAt)
			record.ReceivedAt = utcTimePointer(observation.ReceivedAt)
			if install := observation.Install; install != nil {
				record.State = OpenClawInstallReported
				unitFound := install.UnitFound
				record.GatewayUnitFound = &unitFound
				if validDeploymentIdentifier(install.RunningDirVersion, 128) {
					version := install.RunningDirVersion
					record.Version = &version
					versions[version]++
				}
				if validDeploymentIdentifier(install.NodeVersion, 128) {
					node := install.NodeVersion
					record.NodeVersion = &node
				}
				if validObservedPath(install.RunningDir) && validObservedPath(install.ReleasesDir) {
					record.Release = OpenClawReleaseOther
					if OpenClawRunsFromReleasesDir(*install) {
						record.Release = OpenClawReleaseAIIntune
					}
				}
			}
		}
		job, ok, err := s.store.LatestSucceededJobForResource(machine.MachineID, "openclaw", "openclaw")
		if err != nil {
			return OpenClawInstallsResult{}, err
		}
		if ok {
			record.LastSucceededJob = &OpenClawSucceededJob{JobID: job.JobID}
			if job.TerminalAt != nil {
				record.LastSucceededJob.FinishedAt = utcTimePointer(*job.TerminalAt)
			}
		}
		if record.Version != nil {
			result.VersionKnown++
		}
		if record.Release == OpenClawReleaseAIIntune {
			result.ManagedReleases++
		}
		result.Items = append(result.Items, record)
	}
	result.ActiveMachines = len(result.Items)
	for version, count := range versions {
		result.Versions = append(result.Versions, OpenClawVersionCount{Version: version, Machines: count})
	}
	sort.Slice(result.Versions, func(i, j int) bool {
		if result.Versions[i].Machines != result.Versions[j].Machines {
			return result.Versions[i].Machines > result.Versions[j].Machines
		}
		return result.Versions[i].Version < result.Versions[j].Version
	})
	return result, nil
}

// OpenClawRunsFromReleasesDir says whether the gateway's running folder is a
// release inside the releases folder AI-Intune installs into. A Windows
// Agent reports Windows paths, which the Hub compares as Windows does:
// either slash, any letter case.
func OpenClawRunsFromReleasesDir(install model.OpenClawInstall) bool {
	if install.RunningDir == "" || install.ReleasesDir == "" {
		return false
	}
	if install.Service == model.OpenClawServiceScheduledTask {
		windows := func(value string) string {
			return path.Clean(strings.ToLower(strings.ReplaceAll(value, `\`, "/")))
		}
		releases, running := windows(install.ReleasesDir), windows(install.RunningDir)
		return releases != "." && releases != "/" && strings.HasPrefix(running, strings.TrimSuffix(releases, "/")+"/")
	}
	rel, err := filepath.Rel(filepath.Clean(install.ReleasesDir), filepath.Clean(install.RunningDir))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// validObservedPath accepts an Agent-reported path that is safe to compare:
// not empty, at most 4096 bytes, valid UTF-8 with no surrounding space and
// no control or format characters.
func validObservedPath(value string) bool {
	if value == "" || len(value) > 4096 || !utf8.ValidString(value) || strings.TrimSpace(value) != value {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

func utcTimePointer(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	utc := value.UTC()
	return &utc
}

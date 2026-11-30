package alarm

// The catalogue v2 table: the ONE place that says how the alarm kinds of the lab catalogue (reference/captures,
// AlarmSettings of Node, Xgress and vMFP) are classified when alarm.UseCatalogueV2 is on. It is the table the owner
// confirms once (docs/REDUNDANCY_DELTAS.md 4.1 and open question 4). To change a decision, edit a row; nothing else
// has to move. TestCatalogueV2GoldenDiff prints v1 and v2 side by side for every (app, id) pair of the lab.
//
// Reading a row: the alarm kinds `ids` of the apps `apps` get category `cat` and ServiceAffecting `svc`. The severity
// is the device's own (FromVDCMSeverity of what the vDCM reports), never the category default. A row of category
// `other` is pinned: no blanket rule ("a Major alarm in other is service-affecting") ever promotes it. `why` is the
// reason line of an `other` row and the source (guide page or review) of the others.
//
// What is NOT in this table: the ids of the v1 table (policy.go byTypeID: loss, ETR 290, A/V, redundancy 74, 77,
// 117, 135, 971, 972, 84, 993, licence ...). They keep today's classification in v2 as well, so no existing result
// moves; the only v1 id that v2 changes is the collision 994 (rows below). The Packager alarms are classified by the
// name prefix rule (catalogue.go packagerV2), not here, except the HA ones.

// The apps, as the vDCM spells them in an alarm (RawAlarm.App); NormaliseApp maps any case to these.
const (
	appNode   = "Node"
	appXgress = "XGRESS"
	appVMFP   = "VMFP"
)

// OtherMajorIsServiceAffecting is the owner's switch for the blanket rule "an alarm of category other with the
// device severity Major or Critical is service-affecting" (review B finding F, owner decision Q4). The default is
// false: only the explicit rows below are service-affecting. It never promotes a pinned row.
const OtherMajorIsServiceAffecting = false

// tableRow is one row of the catalogue v2 table.
type tableRow struct {
	group string // the group of docs/REDUNDANCY_DELTAS.md 4.1
	apps  []string
	ids   []int
	cat   Category
	svc   bool
	// merge marks a hitless-merge loss alarm (IsMergeLoss), splice marks a splice or SCTE alarm (IsSpliceAlarm).
	merge, splice bool
	why           string
}

func apps(a ...string) []string { return a }
func ids(i ...int) []int        { return i }

// idRange is first..last inclusive.
func idRange(first, last int) []int {
	var out []int
	for i := first; i <= last; i++ {
		out = append(out, i)
	}
	return out
}

// catalogueTable is the table. Rows are grouped as in docs/REDUNDANCY_DELTAS.md 4.1.
var catalogueTable = []tableRow{
	// ---- service-affecting ------------------------------------------------------------------------------------
	{group: "Bandwidth and bitrate", apps: apps(appXgress), ids: ids(6, 38, 913, 544), cat: CatEquipment, svc: true,
		why: "Bandwidth Exceeded (output, port, input, descrambler): packets are dropped (guide p.1050, 1062)"},
	{group: "Bandwidth and bitrate", apps: apps(appXgress), ids: ids(48, 78), cat: CatLoss, svc: true,
		why: "Payload Bitrate and Stuffing Rate Too Low can trigger TS Out Loss (guide p.1092, 1124)"},

	{group: "Output cannot stream", apps: apps(appNode, appXgress), ids: ids(969), cat: CatEquipment, svc: true,
		why: "IP Alias Error: the TS cannot be streamed (guide p.1053)"},
	{group: "Output cannot stream", apps: apps(appXgress), ids: ids(918, 893), cat: CatEquipment, svc: true,
		why: "VLAN interface missing, FQDN not resolved: the TS cannot be streamed (guide p.1099)"},
	{group: "Output cannot stream", apps: apps(appNode), ids: ids(114), cat: CatEquipment, svc: true,
		why: "Port Already In Use, bind failed: the stream cannot start"},

	{group: "A/V processing failure", apps: apps(appVMFP), ids: ids(996, 997, 843, 857, 998, 95, 92, 564), cat: CatAV, svc: true,
		why: "Video and Audio Output Loss, Processing Error, MFP Overload, Video Format Not Supported, Format and Audio Mismatch, Audio Encoding Failure"},
	{group: "A/V processing failure", apps: apps(appVMFP), ids: ids(90), cat: CatTiming, svc: true,
		why: "No PCR Present (the same result as the v1 name rule)"},

	{group: "SDI and essence input loss", apps: apps(appVMFP), ids: ids(816, 1, 888, 1004), cat: CatLoss, svc: true,
		why: "SDI Input Loss, SDI Sync Loss, SDI Stream Loss, Essence Input Loss"},

	{group: "Input connection loss", apps: apps(appXgress), ids: ids(1025, 1027, 1017, 1019, 1007, 992, 984), cat: CatLoss, svc: true,
		why: "SRT and RIST receiver connection loss, satellite hybrid RIST and satellite input loss, QAM channel error, Zixi connection loss, SRT receiver buffer overflow (the input stops, guide p.1086)"},

	{group: "RTMP", apps: apps(appXgress), ids: ids(937), cat: CatLoss, svc: true, why: "RTMP server not connected"},
	{group: "RTMP", apps: apps(appXgress), ids: ids(897), cat: CatAV, svc: true, why: "RTMP invalid content"},

	{group: "CA that stops content", apps: apps(appXgress), ids: ids(524, 990, 545, 991, 19), cat: CatCA, svc: true,
		why: "Service Not Descrambled, Channel Not Authorized, Packets Dropped by CAM, CA System Mismatch, Scrambling Not Started (guide p.1039, 1070, 1082)"},
	{group: "CA that stops content", apps: apps(appNode, appXgress), ids: ids(898), cat: CatCA, svc: true, why: "Scrambling Not Started"},

	{group: "Output control", apps: apps(appXgress), ids: ids(1021, 1022, 1023, 1024), cat: CatEquipment, svc: true,
		why: "VideoGuard Output Control blocked ASI, IP, SDI or HDMI outputs"},
	{group: "Output control", apps: apps(appVMFP), ids: ids(1023, 1024), cat: CatEquipment, svc: true,
		why: "VideoGuard Output Control blocked SDI or HDMI outputs"},

	{group: "Switching", apps: apps(appXgress), ids: ids(115), cat: CatLoss, svc: true,
		why: "Selected Alternate Service Not Present: the programme on air has no source (owner Q4, [A])"},

	// ---- not service-affecting, but classified ----------------------------------------------------------------
	{group: "ECMG, EMMG, CWG, PSIG, EIS, EMM resources", apps: apps(appNode), ids: ids(18, 21, 22, 23, 24, 30, 529, 530, 896, 916, 994), cat: CatCA,
		why: "CA and scrambling resources; a lost resource breaks scrambled services only after the crypto period (guide p.1060). Node 994 is No EMMG Connection Available"},

	{group: "Redundancy and HA", apps: apps(appXgress), ids: ids(134, 136, 116), cat: CatRedundancy,
		why: "TS Backup Switched, TS In Backup, Service Backup Switched (northbound off in the lab; the redundancy loop and gauges are the source)"},
	{group: "Redundancy and HA", apps: apps(appVMFP), ids: ids(116), cat: CatRedundancy, why: "Service Backup Switched"},
	{group: "Redundancy and HA", apps: apps(appNode), ids: ids(551, 65, 941, 1008), cat: CatRedundancy,
		why: "Device Backup Unmuted, Heartbeat Protocol Error, synced service backup host communication failures (guide p.1015, 1042, 1081)"},
	{group: "Redundancy and HA", apps: apps(appVMFP), ids: ids(887), cat: CatRedundancy,
		why: "SDI over IP Stream Redundancy Switch (a switch, [A] same class as Service Backup Switched)"},

	{group: "Hitless merge", apps: apps(appXgress), ids: ids(795, 1026, 1028), cat: CatRedundancy, merge: true,
		why: "Hitless Merge Redundancy Lost, SRT and RIST Hitless Merge Error: at least one stream of the merge is not received (guide p.985, 1049)"},
	{group: "Hitless merge", apps: apps(appVMFP), ids: ids(795), cat: CatRedundancy, merge: true, why: "Hitless Merge Redundancy Lost"},
	{group: "Hitless merge", apps: apps(appVMFP), ids: ids(791, 792, 794), cat: CatOther,
		why: "RTP and FEC statistic thresholds (30 s window): a quality signal, not a loss of a leg"},

	{group: "Packager HA", apps: apps(appXgress), ids: ids(890, 912), cat: CatRedundancy,
		why: "Packager HA Unsynchronized Sources, different Keyserver configurations: a redundancy risk, not a loss"},

	{group: "Collision 994", apps: apps(appXgress), ids: ids(994), cat: CatOther,
		why: "ECT Timeout: not a CA resource alarm (v1 filed it under No EMMG Connection Available: ca, minor)"},

	{group: "Hardware", apps: apps(appNode), ids: ids(32788, 32789), cat: CatEquipment,
		why: "DekTec Low Fan Speed and High Temperature (guide p.1040-41)"},

	// ---- other, pinned: the reason line is the decision --------------------------------------------------------
	{group: "Splice and SCTE", apps: apps(appXgress), ids: ids(137, 256, 547, 910, 838, 57), cat: CatOther, splice: true,
		why: "Splice problem, Splice_request Denied, Splice Aborted On Video Loss, overlapping use of TS for ad insertion, video codec not supported on splicer, insertion channel active: a splice is not a failover (WP12)"},
	{group: "Splice and SCTE", apps: apps(appVMFP), ids: ids(940, 978, 979), cat: CatOther, splice: true,
		why: "SCTE-35 source PID mismatch, SCTE-104 out-of-band AS not connected or inconsistent"},
	{group: "Splice and SCTE", apps: apps(appNode), ids: ids(806), cat: CatOther, splice: true, why: "ESAM HTTPD problem"},

	{group: "Statmux and URC", apps: apps(appXgress), ids: concat(idRange(534, 537), ids(770, 771, 772, 773, 774, 777, 778, 785, 786, 960, 961)), cat: CatOther,
		why: "Statmux (VSE, pool, realignment, URC data PID): statmux is backlog (rank 10), not judged"},
	{group: "Statmux and URC", apps: apps(appVMFP), ids: ids(775, 830, 831, 832, 964, 965, 986, 988), cat: CatOther,
		why: "Statmux and URC configuration alarms: backlog"},

	{group: "Watermarking", apps: apps(appXgress), ids: idRange(900, 905), cat: CatOther,
		why: "Watermarking SEI and forensic data: the programme runs"},

	// ---- everything else that is Major: other, not service-affecting, pinned ------------------------------------
	{group: "Everything else", apps: apps(appVMFP), ids: ids(807, 809, 810, 811, 848, 849, 850, 892, 928, 936, 942, 1011), cat: CatOther,
		why: "Logo, subtitle, caption, slate and L-band insertion failures: the feature fails, the programme runs"},
	{group: "Everything else", apps: apps(appVMFP), ids: ids(36, 825, 826, 827, 828, 840, 841, 968, 977, 980, 987, 1000), cat: CatOther,
		why: "Ancillary data: PMT size, VBI, ARIB B37, RDD6, Dolby E, SMPTE-2038"},
	{group: "Everything else", apps: apps(appXgress), ids: ids(36), cat: CatOther, why: "PMT section exceeds 1K"},
	{group: "Everything else", apps: apps(appVMFP), ids: ids(557, 560, 562, 817, 818, 829, 894, 909, 967), cat: CatOther,
		why: "Audio processing resources, buffer, mix and sample-rate alarms"},
	{group: "Everything else", apps: apps(appVMFP), ids: ids(559, 787, 856, 884, 927, 939, 966, 989, 1005, 1016, 1020), cat: CatOther,
		why: "Video format, frame rate, HDR, cropping, decoder latency and VQM alarms: quality, not a loss"},
	{group: "Everything else", apps: apps(appVMFP), ids: ids(97, 852, 914, 999), cat: CatOther,
		why: "SDI hardware and signal alarms (input bandwidth, card version, essence out of sync, genlock): not in the owner's list; a candidate"},
	{group: "Everything else", apps: apps(appVMFP), ids: ids(1029, 1030), cat: CatOther, why: "ST2110 not using Rivermax"},
	{group: "Everything else", apps: apps(appXgress), ids: ids(41, 76, 89, 513, 808, 842, 917, 895, 1018), cat: CatOther,
		why: "FEC, dejitter and ASI buffer resets, SI table limits, SPAR key index, RIST metadata marker: not in the owner's list; candidates"},
	{group: "Everything else", apps: apps(appXgress), ids: ids(943, 944, 982), cat: CatOther,
		why: "Maximum SRT or RIST clients connected, SRT dropped packet threshold"},
}

func concat(a, b []int) []int { return append(append([]int(nil), a...), b...) }

// ambiguousIDs are the alarm ids that mean different things in different apps. They are never looked up by id alone:
// 994 is "ECT Timeout" in Xgress and "No EMMG Connection Available" in Node (review B finding B).
var ambiguousIDs = map[int]bool{994: true}

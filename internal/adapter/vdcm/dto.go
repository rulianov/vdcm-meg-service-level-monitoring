package vdcm

import "encoding/json"

// Tolerant DTOs of the inventory endpoints. Every json tag below is a vDCM
// field the adapter reads; the package README lists them and a test keeps the
// two in step. Fields not listed here are ignored (and still present in each
// entity's Raw). Field names are taken from the lab captures and the API
// documentation, including its spellings.

// ---- sources ---------------------------------------------------------------

type tsBackupDTO struct {
	Mode str `json:"tsBackupMode"`
	// ActiveBackupTS is a pointer so that "the device did not say" (nil) differs from "the main is active" (0).
	ActiveBackupTS       *num        `json:"activeBackupTS"`
	BackupActivationMode str         `json:"backupActivationMode"`
	DelayMainToBackup    *num        `json:"delayMainToBackup"`
	DelayBackupToMain    *num        `json:"delayBackupToMain"`
	BackupTSs            []sourceDTO `json:"backupTSs"`
}

// activeIdx is activeBackupTS as the legacy model reads it: 0 (the main) when the device did not say.
func (t tsBackupDTO) activeIdx() int {
	if t.ActiveBackupTS == nil {
		return 0
	}
	return t.ActiveBackupTS.int()
}

type xgressSourceDTO struct {
	Interface       str             `json:"interface"`
	VlanID          num             `json:"vlanId"`
	SourceIP        str             `json:"sourceIp"`
	TargetIP        str             `json:"targetIp"`
	TargetUDP       num             `json:"targetUdp"`
	TSID            *num            `json:"TSID"`
	ONID            *num            `json:"ONID"`
	TSStandard      str             `json:"tsStandard"`
	SptsRoutingMode str             `json:"sptsRoutingMode"`
	SourceIPs       strList         `json:"sourceIps"`
	Tags            strList         `json:"tags"`
	ChannelID       str             `json:"channelId"`
	HitlessMerge    json.RawMessage `json:"hitlessMerge"` // object for XGRESS, string for SRT/RIST
	TSBackup        *tsBackupDTO    `json:"tsBackup"`
}

type srtEndpointDTO struct {
	SourceIP        str `json:"sourceIP"`
	SourceUDP       num `json:"sourceUdp"`
	ReceptionPort   num `json:"receptionPort"`
	Interface       str `json:"interface"`
	VlanID          num `json:"vlanId"`
	SourceIPOverule str `json:"sourceIpOverrule"`
}

type srtBackupStreamDTO struct {
	Mode     str            `json:"mode"`
	Source   srtEndpointDTO `json:"source"`
	StreamID str            `json:"streamId"`
}

type srtSourceDTO struct {
	TargetUDP    num                 `json:"targetUdp"`
	Mode         str                 `json:"mode"`
	TSID         *num                `json:"TSID"`
	ONID         *num                `json:"ONID"`
	Source       srtEndpointDTO      `json:"source"`
	StreamID     str                 `json:"streamId"`
	ReceiveMode  str                 `json:"receiveMode"`
	ReceiveState str                 `json:"receiveState"`
	HitlessMerge str                 `json:"hitlessMerge"`
	BackupStream *srtBackupStreamDTO `json:"backupStream"`
	Tags         strList             `json:"tags"`
	ChannelID    str                 `json:"channelId"`
	TSBackup     *tsBackupDTO        `json:"tsBackup"`
}

type ristEndpointDTO struct {
	SourceIP      str `json:"sourceIP"`
	SourceUDP     num `json:"sourceUdp"`
	ReceptionPort num `json:"receptionPort"`
	Interface     str `json:"interface"`
}

type ristBackupStreamDTO struct {
	Mode   str             `json:"mode"`
	Source ristEndpointDTO `json:"source"`
}

type ristSourceDTO struct {
	TargetUDP    num                  `json:"targetUdp"`
	Mode         str                  `json:"mode"`
	Profile      str                  `json:"profile"`
	TSID         *num                 `json:"TSID"`
	ONID         *num                 `json:"ONID"`
	Source       ristEndpointDTO      `json:"source"`
	ReceiveMode  str                  `json:"receiveMode"`
	ReceiveState str                  `json:"receiveState"`
	HitlessMerge str                  `json:"hitlessMerge"`
	BackupStream *ristBackupStreamDTO `json:"backupStream"`
	Tags         strList              `json:"tags"`
	ChannelID    str                  `json:"channelId"`
	TSBackup     *tsBackupDTO         `json:"tsBackup"`
}

type zixiSourceEndpointDTO struct {
	StreamName   str     `json:"streamName"`
	SourceIP     str     `json:"sourceIP"`
	SourceUDP    num     `json:"sourceUdp"`
	AltSourceIPs strList `json:"altSourceIPs"`
	Interface    str     `json:"interface"`
}

type zixiSourceDTO struct {
	TargetUDP  num                   `json:"targetUdp"`
	StreamType str                   `json:"streamType"`
	Source     zixiSourceEndpointDTO `json:"source"`
	TSID       *num                  `json:"TSID"`
	ONID       *num                  `json:"ONID"`
	Tags       strList               `json:"tags"`
	ChannelID  str                   `json:"channelId"`
	TSBackup   *tsBackupDTO          `json:"tsBackup"`
}

type abr2tsSourceDTO struct {
	Protocol           str          `json:"protocol"`
	ABRURL             str          `json:"ABR_Url"`
	BackupURL          str          `json:"backupUrl"`
	SecondaryMainURL   str          `json:"secondaryMainUrl"`
	SecondaryBackupURL str          `json:"secondaryBackupUrl"`
	StreamKey          str          `json:"streamKey"`
	TargetUDP          num          `json:"targetUdp"`
	TSID               *num         `json:"TSID"`
	ONID               *num         `json:"ONID"`
	ReceiveMode        str          `json:"receiveMode"`
	ReceiveState       str          `json:"receiveState"`
	Interface          str          `json:"interface"`
	Tags               strList      `json:"tags"`
	ChannelID          str          `json:"channelId"`
	TSBackup           *tsBackupDTO `json:"tsBackup"`
}

type tsfileSourceDTO struct {
	TargetUDP num  `json:"targetUdp"`
	TSID      *num `json:"TSID"`
	ONID      *num `json:"ONID"`
	Source    struct {
		FileName  str  `json:"fileName"`
		Streaming flag `json:"streaming"`
	} `json:"source"`
	Tags      strList `json:"tags"`
	ChannelID str     `json:"channelId"`
}

// otherSourceDTO covers the source types without a transport the correlation
// engine keys on: ASI, SDI, ST 2022-6, ST 2110, NDI and the RF types.
type otherSourceDTO struct {
	Interface  str          `json:"interface"`
	UserName   str          `json:"userName"`
	StreamName str          `json:"streamName"`
	Frequency  num          `json:"frequency"`
	TargetIP   str          `json:"targetIp"`
	TargetUDP  *num         `json:"targetUdp"`
	TSID       *num         `json:"TSID"`
	ONID       *num         `json:"ONID"`
	Tags       strList      `json:"tags"`
	ChannelID  str          `json:"channelId"`
	TSBackup   *tsBackupDTO `json:"tsBackup"`
}

type sourceDTO struct {
	ID        str `json:"id"`
	SwRef     str `json:"sw_ref"`
	InputType str `json:"inputType"`

	Xgress  *xgressSourceDTO `json:"xgressSettings"`
	ABR2TS  *abr2tsSourceDTO `json:"abr2tsSettings"`
	Zixi    *zixiSourceDTO   `json:"zixiSettings"`
	SRT     *srtSourceDTO    `json:"srtSettings"`
	RIST    *ristSourceDTO   `json:"ristSettings"`
	TSFile  *tsfileSourceDTO `json:"tsfileSettings"`
	ASI     *otherSourceDTO  `json:"asiSettings"`
	SDI     *otherSourceDTO  `json:"sdiSettings"`
	ST20226 *otherSourceDTO  `json:"st20226Settings"`
	ST2110  *otherSourceDTO  `json:"st2110Settings"`
	NDI     *otherSourceDTO  `json:"ndiSettings"`
	ISDBT   *otherSourceDTO  `json:"isdbtSettings"`
	ATSC1   *otherSourceDTO  `json:"atsc1Settings"`
	ATSC3   *otherSourceDTO  `json:"atsc3Settings"`
	DVBT    *otherSourceDTO  `json:"dvbtSettings"`
	DVBS2   *otherSourceDTO  `json:"dvbs2Settings"`
}

type sourcesBackupItemDTO struct {
	SourceID str         `json:"sourceId"`
	TSBackup tsBackupDTO `json:"tsBackup"`
}

type srtSourceItemDTO struct {
	SourceID    str `json:"sourceId"`
	SRTSettings struct {
		Mode     str            `json:"mode"`
		StreamID str            `json:"streamId"`
		Source   srtEndpointDTO `json:"source"`
	} `json:"srtSettings"`
}

// ---- input services ---------------------------------------------------------

type svcSettingsDTO struct {
	ServiceID         *num `json:"serviceId"`
	ServiceSystemName str  `json:"serviceSystemName"`
	ServiceUserName   str  `json:"serviceUserName"`
	SyncID            str  `json:"syncId"`
}

type inputServiceDTO struct {
	ID        str        `json:"id"`
	SwRef     str        `json:"sw_ref"`
	InputType str        `json:"inputType"`
	Source    *sourceDTO `json:"source"`

	Xgress *svcSettingsDTO `json:"xgressSettings"`
	ABR2TS *svcSettingsDTO `json:"abr2tsSettings"`
	ASI    *svcSettingsDTO `json:"asiSettings"`
	SDI    *svcSettingsDTO `json:"sdiSettings"`
	ISDBT  *svcSettingsDTO `json:"isdbtSettings"`
	ATSC1  *svcSettingsDTO `json:"atsc1Settings"`
	DVBT   *svcSettingsDTO `json:"dvbtSettings"`
	DVBS2  *svcSettingsDTO `json:"dvbs2Settings"`
}

// ---- output TS and output services -------------------------------------------

type srtTargetDTO struct {
	DestinationIP   str `json:"destinationIP"`
	DestinationUDP  num `json:"destinationUdp"`
	ReceptionPort   num `json:"receptionPort"`
	Interface       str `json:"interface"`
	VlanID          num `json:"vlanId"`
	SourceIPOverule str `json:"sourceIpOverrule"`
}

type peerBackupDTO struct {
	Mode     str          `json:"mode"`
	StreamID str          `json:"streamId"`
	Target   srtTargetDTO `json:"target"`
}

// srtOutputDTO serves SRT and RIST output blocks; RIST has no streamId or
// interface in the target. Interface and TargetUDP exist on loop-through TSs.
type srtOutputDTO struct {
	Interface        str            `json:"interface"`
	TargetUDP        num            `json:"targetUdp"`
	Mode             str            `json:"mode"`
	Profile          str            `json:"profile"`
	MaxClients       num            `json:"maxClients"`
	ConnectedClients num            `json:"connectedClients"`
	StreamID         str            `json:"streamId"`
	Target           srtTargetDTO   `json:"target"`
	DualStreaming    str            `json:"dualStreaming"`
	BackupStream     *peerBackupDTO `json:"backupStream"`
}

type zixiTargetDTO struct {
	StreamName     str `json:"streamName"`
	Destination    str `json:"destination"`
	DestinationUDP num `json:"destinationUdp"`
	Interface      str `json:"interface"`
	VlanID         num `json:"vlanId"`
}

type zixiOutputDTO struct {
	Interface str           `json:"interface"`
	TargetUDP num           `json:"targetUdp"`
	Target    zixiTargetDTO `json:"target"`
}

type rtmpOutputDTO struct {
	DestinationURL str `json:"destinationUrl"`
	StreamKey      str `json:"streamKey"`
}

type httpOutputDTO struct {
	StreamName str `json:"streamName"`
	Servers    []struct {
		URL str `json:"url"`
	} `json:"servers"`
}

type xgressOutputDTO struct {
	Interface str `json:"interface"`
	TargetIP  str `json:"targetIp"`
	TargetUDP num `json:"targetUdp"`
	VlanID    num `json:"vlanId"`
}

type outputTSDTO struct {
	ID              str     `json:"id"`
	SwRef           str     `json:"sw_ref"`
	Name            str     `json:"name"`
	OutputType      str     `json:"outputType"`
	Interface       str     `json:"interface"`
	TargetIP        str     `json:"targetIp"`
	TargetUDP       *num    `json:"targetUdp"`
	TSID            *num    `json:"TSID"`
	ONID            *num    `json:"ONID"`
	Tags            strList `json:"tags"`
	ChannelID       str     `json:"channelId"`
	SourceIPAddress str     `json:"sourceIPAddress"`
	OutputProtocol  str     `json:"outputProtocol"`
	RateMode        str     `json:"rateMode"`
	Rate            num     `json:"rate"`
	Streaming       str     `json:"streaming"`
	VLAN            *struct {
		VlanID *num `json:"vlanId"`
	} `json:"vlan"`

	SRT  *srtOutputDTO  `json:"srtSettings"`
	RIST *srtOutputDTO  `json:"ristSettings"`
	Zixi *zixiOutputDTO `json:"zixiSettings"`
	RTMP *rtmpOutputDTO `json:"rtmpSettings"`
	HTTP *httpOutputDTO `json:"httpSettings"`
	// Loop-through TSs nest their transport in xgressSettings.
	Xgress *xgressOutputDTO `json:"xgressSettings"`
}

type outputServiceDTO struct {
	ID                 str          `json:"id"`
	SwRef              str          `json:"sw_ref"`
	Name               str          `json:"name"`
	ExternalIdentifier str          `json:"externalIdentifier"`
	SID                *num         `json:"sid"`
	OutputTS           *outputTSDTO `json:"outputTS"`
	// ServiceBackup is the output service's own failover setting (API doc OutputService_serviceBackup, since V14_00_03).
	// The routing lists of the lab devices (v3, captures) carry a trimmed outputService without it; the v2 list is
	// documented with it. It is read when present; the authoritative read is OutputServices (outputServiceBackupDTO).
	ServiceBackup *serviceBackupDTO `json:"serviceBackup"`
}

// outputServiceBackupDTO is the slice of one GET /api/v2/OutputServices item the adapter needs: the id and
// serviceBackup{serviceBackupMode, delayMainToBackup, delayBackupToMain}, the mode and delays of the backup services of
// that output service's main, alternate and merged services (guide p.1003-1004, "Output Service Backup" page).
type outputServiceBackupDTO struct {
	ID            str               `json:"id"`
	ServiceBackup *serviceBackupDTO `json:"serviceBackup"`
}

type descrambledDTO struct {
	DescrambledServiceID str `json:"descrambledServiceId"`
}

type processedDTO struct {
	SourceID  str `json:"sourceId"`
	SourceURL str `json:"sourceUrl"`
}

type routingDTO struct {
	ID                 str               `json:"id"`
	InputService       *inputServiceDTO  `json:"inputService"`
	DescrambledService *descrambledDTO   `json:"descrambledService"`
	ProcessedService   *processedDTO     `json:"processedService"`
	OutputService      *outputServiceDTO `json:"outputService"`
}

type outputTSRoutingDTO struct {
	ID         str          `json:"id"`
	Source     *sourceDTO   `json:"source"`
	OutputLTTS *outputTSDTO `json:"outputLTTS"`
}

type descramblingOutputDTO struct {
	DescrambledServiceID str               `json:"descrambledServiceId"`
	OutputService        *outputServiceDTO `json:"outputService"`
}

type descramblingRoutingDTO struct {
	ID           str                     `json:"id"`
	InputService *inputServiceDTO        `json:"inputService"`
	Source       *sourceDTO              `json:"source"`
	Outputs      []descramblingOutputDTO `json:"outputs"`
}

// ---- processing services ------------------------------------------------------

type profileDTO struct {
	SwRef         str     `json:"sw_ref"`
	ProfileID     str     `json:"profileId"`
	ServiceID     str     `json:"serviceId"`
	AudioProfiles strList `json:"audioProfiles"`
	Codec         str     `json:"codec"`
	HResolution   num     `json:"hResolution"`
	VResolution   num     `json:"vResolution"`
	FrameRate     str     `json:"frameRate"`
	Profile       str     `json:"profile"`
	Level         str     `json:"level"`
	RateMode      str     `json:"rateMode"`
	EsRate        num     `json:"esRate"`
}

// serviceBackupDTO is the failover setting of a service: processing.serviceBackup (a processing service) and
// outputService.serviceBackup (an output service; same three fields, a separate setting on a separate resource).
type serviceBackupDTO struct {
	Mode              str  `json:"serviceBackupMode"`
	DelayMainToBackup *num `json:"delayMainToBackup"`
	DelayBackupToMain *num `json:"delayBackupToMain"`
}

type processingDTO struct {
	ID             str `json:"id"`
	SwRef          str `json:"sw_ref"`
	ProcessingType str `json:"processingType"`
	ServiceID      str `json:"serviceId"` // decode processing
	ChannelID      str `json:"channelId"`
	ServiceSetting *struct {
		UserName str `json:"userName"`
	} `json:"serviceSettings"`
	ServiceBackup *serviceBackupDTO `json:"serviceBackup"`
	VideoSettings *struct {
		ServiceID str          `json:"serviceId"`
		Codec     str          `json:"codec"`
		Profiles  []profileDTO `json:"profiles"`
	} `json:"videoSettings"`
	PipSettings *struct {
		ServiceID str `json:"serviceId"`
	} `json:"pipSettings"`
}

// processingOutputDTO is one entry of outputs[]: ABR and linear services bind
// an output service; decode services list decode outputs (interface,
// outputType) there.
type processingOutputDTO struct {
	VideoProfileID      str               `json:"videoProfileId"`
	ProcessingServiceID str               `json:"processingServiceId"`
	OutputService       *outputServiceDTO `json:"outputService"`

	ID         str `json:"id"`
	SwRef      str `json:"sw_ref"`
	Interface  str `json:"interface"`
	OutputType str `json:"outputType"`
	UserName   str `json:"userName"`
	Streaming  str `json:"streaming"`
	ChannelID  str `json:"channelId"`
	NmosUUID   str `json:"nmosUUID"`
}

type processingServiceDTO struct {
	ID                 str                   `json:"id"`
	SwRef              str                   `json:"sw_ref"`
	Name               str                   `json:"name"`
	ExternalIdentifier str                   `json:"externalIdentifier"`
	InputService       *inputServiceDTO      `json:"inputService"`
	DescrambledService *descrambledDTO       `json:"descrambledService"`
	Processing         *processingDTO        `json:"processing"`
	Outputs            []processingOutputDTO `json:"outputs"`
}

// ---- alternates ----------------------------------------------------------------

type backupServiceDTO struct {
	BackupServiceID str `json:"backupServiceId"`
	ActiveState     str `json:"activeState"`
}

type mergedBackupDTO struct {
	MergedBackupServiceID str `json:"mergedBackupServiceId"`
	ActiveState           str `json:"activeState"`
}

type mergedServiceDTO struct {
	MergedServiceID str               `json:"mergedServiceId"`
	BackupServices  []mergedBackupDTO `json:"backupServices"`
}

type alternateSourceDTO struct {
	SourceServiceID     str                `json:"sourceServiceId"`
	AlternateSourceID   *num               `json:"alternateSourceId"`
	ActiveState         str                `json:"activeState"`
	AlternateSourceName str                `json:"alternateSourceName"`
	BackupServices      []backupServiceDTO `json:"backupServices"`
	MergedServices      []mergedServiceDTO `json:"mergedServices"`
}

type outputAlternatesDTO struct {
	OutputServiceID str `json:"outputServiceId"`
	OutputService   *struct {
		Name       str  `json:"name"`
		SID        *num `json:"sid"`
		OutputTsID str  `json:"outputTsId"`
	} `json:"outputService"`
	AlternateSources []alternateSourceDTO `json:"alternateSources"`
}

type processingAlternatesDTO struct {
	ProcessingServiceID str `json:"processingServiceId"`
	ProcessingType      str `json:"processingType"`
	ProcessingService   *struct {
		Name str  `json:"name"`
		SID  *num `json:"sid"`
	} `json:"processingService"`
	AlternateSources []alternateSourceDTO `json:"alternateSources"`
}

// ---- packagers -------------------------------------------------------------------

type packagerATSDTO struct {
	ID           str `json:"id"`
	OutputTSID   str `json:"outputTSId"`
	OutputTSName str `json:"outputTSName"`
	Name         str `json:"name"`
}

type packagerServerDTO struct {
	StorageURL    str `json:"storageURL"`
	PublishingURL str `json:"publishingURL"`
}

type packagerPresentationDTO struct {
	Name str `json:"name"`
}

type packagerFormatBodyDTO struct {
	Servers           []packagerServerDTO       `json:"servers"`
	Presentations     []packagerPresentationDTO `json:"presentations"`
	DashPresentations []packagerPresentationDTO `json:"dash_presentations"`
	HLSPresentations  []packagerPresentationDTO `json:"hls_presentations"`
}

type packagerFormatDTO struct {
	ID      str                    `json:"id"`
	Publish str                    `json:"publish"`
	Type    str                    `json:"type"`
	HLS     *packagerFormatBodyDTO `json:"hls"`
	HLSMP4  *packagerFormatBodyDTO `json:"hls_mp4"`
	DashISO *packagerFormatBodyDTO `json:"dash_iso"`
	HSS     *packagerFormatBodyDTO `json:"hss"`
	CIF     *packagerFormatBodyDTO `json:"cif"`
	CMAF    *packagerFormatBodyDTO `json:"cmaf"`
}

type packagerDTO struct {
	ID                   str                 `json:"id"`
	SwRef                str                 `json:"sw_ref"`
	Name                 str                 `json:"name"`
	Interface            str                 `json:"interface"`
	Type                 str                 `json:"type"`
	ProcessingMode       str                 `json:"processingMode"`
	SegmentationBoundary str                 `json:"segmentationBoundaries"`
	ATS                  []packagerATSDTO    `json:"ats"`
	Formats              []packagerFormatDTO `json:"formats"`
	HighAvailability     *struct {
		Mode str `json:"synchronizationMode"`
		ID   str `json:"synchronizationId"`
	} `json:"highAvailability"`
}

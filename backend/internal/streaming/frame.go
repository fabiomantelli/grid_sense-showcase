package streaming

// TelemetryFrame mirrors the JSON frame produced by grid-sense-broker.
type TelemetryFrame struct {
	SiteID string  `json:"site_id"`
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
	Region string  `json:"region"`
	Ts     float64 `json:"ts"`
	Freq   float64 `json:"freq"`
	VMag   float64 `json:"vmag"`
	VAng   float64 `json:"vang"`
	P      float64 `json:"p"`
	Q      float64 `json:"q"`
}

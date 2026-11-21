package config

// DevCalloutSeed / DevCalloutIssuer are the DEVELOPMENT auth-callout account
// keys (.env.example). Production refuses the seed; scripts/gen-secrets.sh
// creates a fresh pair.
const (
	DevCalloutSeed   = "SAAIRLY46ZWOQEQVXL5X3EW7V2RBXDCM5PPRZMYL33IB2K4UGVKHU3VGBU"
	DevCalloutIssuer = "ABM77UDRA37KAG25HFLCHRFBGKVMIGJF4HFO3QRJ24MC5JNUNDENZ5PF"
)

package s3

import "testing"

func TestApplyDefaultsRegion(t *testing.T) {
	cases := []struct {
		name         string
		region       string
		endpoint     string
		wantRegion   string
		wantEndpoint string
	}{
		{
			name:         "empty region defaults to us-east-1",
			wantRegion:   "us-east-1",
			wantEndpoint: "https://s3.amazonaws.com",
		},
		{
			name:         "empty endpoint derived from region",
			region:       "eu-west-1",
			wantRegion:   "eu-west-1",
			wantEndpoint: "https://s3.eu-west-1.amazonaws.com",
		},
		{
			name:         "explicit endpoint is kept",
			region:       "ap-southeast-1",
			endpoint:     "https://minio.local:9000",
			wantRegion:   "ap-southeast-1",
			wantEndpoint: "https://minio.local:9000",
		},
		{
			name:         "whitespace region defaults",
			region:       "   ",
			wantRegion:   "us-east-1",
			wantEndpoint: "https://s3.amazonaws.com",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Region: tc.region, Endpoint: tc.endpoint}
			cfg.ApplyDefaults()
			if cfg.Region != tc.wantRegion {
				t.Errorf("Region = %q, want %q", cfg.Region, tc.wantRegion)
			}
			if cfg.Endpoint != tc.wantEndpoint {
				t.Errorf("Endpoint = %q, want %q", cfg.Endpoint, tc.wantEndpoint)
			}
		})
	}
}

func TestNewClientSignsWithDefaultedRegion(t *testing.T) {
	client, err := NewClient(&Config{
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
		BucketName:      "bucket",
	})
	if err != nil {
		t.Fatal(err)
	}
	if client.region != "us-east-1" {
		t.Fatalf("client region = %q, want us-east-1", client.region)
	}
	if client.endpoint != "https://s3.amazonaws.com" {
		t.Fatalf("client endpoint = %q, want the AWS default", client.endpoint)
	}
}

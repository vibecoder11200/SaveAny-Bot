package storage

import "testing"

func TestS3ConfigDefaultsAndValidation(t *testing.T) {
	valid := S3StorageConfig{
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
		BucketName:      "bucket",
		BasePath:        "saveany",
	}
	cases := []struct {
		name    string
		mutate  func(*S3StorageConfig)
		wantErr bool
	}{
		{
			name:   "empty endpoint and region are accepted",
			mutate: func(c *S3StorageConfig) {},
		},
		{
			name:   "explicit endpoint and region",
			mutate: func(c *S3StorageConfig) { c.Endpoint = "https://minio.local:9000"; c.Region = "eu-west-1" },
		},
		{
			name:    "missing credentials",
			mutate:  func(c *S3StorageConfig) { c.SecretAccessKey = "" },
			wantErr: true,
		},
		{
			name:    "missing bucket",
			mutate:  func(c *S3StorageConfig) { c.BucketName = "" },
			wantErr: true,
		},
		{
			name:    "missing base path",
			mutate:  func(c *S3StorageConfig) { c.BasePath = "" },
			wantErr: true,
		},
		{
			name:    "region with whitespace",
			mutate:  func(c *S3StorageConfig) { c.Region = "us east 1" },
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := valid
			tc.mutate(&cfg)
			err := cfg.Validate()
			if tc.wantErr && err == nil {
				t.Fatal("Validate() = nil, want an error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestS3ConfigDefaultsFromJSON(t *testing.T) {
	raw := `{"access_key_id":"key","secret_access_key":"secret","bucket_name":"bucket","base_path":"saveany"}`
	cfg, err := NewStorageConfigFromJSON(1, "s3", "s3", true, []byte(raw))
	if err != nil {
		t.Fatalf("NewStorageConfigFromJSON: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil for omitted endpoint and region", err)
	}
}

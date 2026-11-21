#!/bin/sh
# SeaweedFS all-in-one (master + volume + filer + S3 gateway) for ANSL Ground
# Control. Renders the S3 identity file from the environment so credentials
# live only in .env, then starts the server. The S3 API listens on 8333.
set -eu
: "${ORGCS_S3_ACCESS_KEY:?}" "${ORGCS_S3_SECRET_KEY:?}"
umask 077
cat >/tmp/s3.json <<JSON
{
  "identities": [
    {
      "name": "orgcs-backend",
      "credentials": [{ "accessKey": "${ORGCS_S3_ACCESS_KEY}", "secretKey": "${ORGCS_S3_SECRET_KEY}" }],
      "actions": ["Admin", "Read", "List", "Tagging", "Write"]
    }
  ]
}
JSON
exec weed server -dir=/data -ip=seaweedfs -ip.bind=0.0.0.0 \
  -master.volumeSizeLimitMB="${SEAWEEDFS_VOLUME_SIZE_MB:-1024}" -volume.max=0 \
  -filer -s3 -s3.port=8333 -s3.config=/tmp/s3.json

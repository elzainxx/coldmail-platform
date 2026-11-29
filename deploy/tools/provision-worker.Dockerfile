# Module 2's own token tool (tools/provision-worker in the send-managed checkout), built from the PINNED checkout and used by deploy/init-secrets.sh to mint the bundle's bearer tokens and their bcrypt hashes
# (the same tool the harness mints its tokens with). Build context = the root of the coldmail-send-managed checkout deploy/build.sh fetched; the context is never modified. The tool prints a key ONCE and
# its hash; it needs no network and no volume at run time.
FROM golang:1.26-alpine@sha256:87c65a688975c0b1d4585d204874c45ca78354670e3a5f11368c5a492303d696 AS build
WORKDIR /src
COPY tools/provision-worker/go.mod tools/provision-worker/go.sum ./
RUN go mod download
COPY tools/provision-worker/ ./
RUN CGO_ENABLED=0 GOTOOLCHAIN=local go build -o /out/provision-worker .

FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
RUN adduser -D -u 10010 provision
USER provision
COPY --from=build /out/provision-worker /usr/local/bin/provision-worker
ENTRYPOINT ["/usr/local/bin/provision-worker"]

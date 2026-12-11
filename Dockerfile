FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY migrations/ migrations/
COPY cmd/ cmd/
COPY internal/ internal/
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=readonly -trimpath -buildvcs=false -o /out/parcelvault ./cmd/parcelvault

FROM alpine:3@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
COPY --from=build /out/parcelvault /usr/local/bin/parcelvault
RUN mkdir -p /var/lib/parcelvault && chown 65532:65532 /var/lib/parcelvault && chmod 700 /var/lib/parcelvault
USER 65532:65532
ENV PARCELVAULT_SQLITE_PATH=/var/lib/parcelvault/parcelvault.db
ENV PARCELVAULT_LISTEN_ADDR=0.0.0.0:8080
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/parcelvault"]

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder

WORKDIR /src

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=
ARG BRANCH=
ARG COMMIT=
ARG BUILD_TIME=

COPY go.mod go.sum ./
RUN go mod download

COPY main.go ./
COPY internal ./internal

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags "-s -w -X 'drivebrowser/internal/buildinfo.Version=${VERSION}' -X 'drivebrowser/internal/buildinfo.Branch=${BRANCH}' -X 'drivebrowser/internal/buildinfo.Commit=${COMMIT}' -X 'drivebrowser/internal/buildinfo.BuildTime=${BUILD_TIME}'" \
    -o /out/drivebrowser .

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/drivebrowser /usr/local/bin/drivebrowser

ENV DRIVEBROWSER_LISTEN=0.0.0.0:6742
EXPOSE 6742

USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/drivebrowser"]

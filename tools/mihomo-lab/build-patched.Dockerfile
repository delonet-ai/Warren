ARG WARREN_BUILDER
FROM ${WARREN_BUILDER} AS deps
WORKDIR /src
ENV GOTOOLCHAIN=local CGO_ENABLED=0 GOOS=linux GOARCH=arm64
COPY baseline/go.mod baseline/go.sum ./
RUN go mod download

FROM deps AS baseline
COPY baseline/ ./
RUN --network=none GOPROXY=off go test -mod=readonly -run TestWarren ./component/fakeip ./dns

FROM deps AS patched
COPY patched/ ./
RUN --network=none GOPROXY=off go test -mod=readonly -v ./component/fakeip ./component/profile/cachefile ./dns
RUN --network=none GOPROXY=off go vet -mod=readonly ./component/fakeip ./component/profile/cachefile ./dns
RUN --network=none GOPROXY=off go build -mod=readonly -tags with_gvisor -trimpath -buildvcs=false -ldflags '-X github.com/metacubex/mihomo/constant.Version=v1.19.34-warren.2 -X github.com/metacubex/mihomo/constant.BuildTime=2026-12-10T00:00:00Z -w -s -buildid=' -o /out/mihomo .

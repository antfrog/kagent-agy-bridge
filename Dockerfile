FROM docker.io/library/golang:1.27.4-bookworm@sha256:8c4f7ee39e95f12739404475e5be21f2be462ddeb4470eb0f88f5edbd330a375 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go test -mod=readonly -trimpath ./... \
    && CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w" -o /byo-cli-agents .

FROM docker.io/library/alpine:3.23@sha256:644c1ad8fc45cc581ab1b5ea7ec1bebc9b037fd4801ad697ca124deb3f9c9332
RUN apk add --no-cache curl \
    && install -d -m 0750 -o 1000 -g 1000 /config /opt/agy
COPY --from=build /byo-cli-agents /usr/local/bin/byo-cli-agents
RUN ln -s byo-cli-agents /usr/local/bin/agy-bridge
COPY LICENSE NOTICE /usr/local/share/licenses/byo-cli-agents/
COPY --chmod=0555 install-agy.sh /usr/local/bin/install-agy
USER 1000:1000
ENTRYPOINT ["/usr/local/bin/byo-cli-agents"]

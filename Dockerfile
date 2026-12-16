FROM golang:1.23-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -trimpath -o /out/adtech-demo ./cmd/adtech-demo && \
    CGO_ENABLED=0 go build -trimpath -o /out/adtech-reclaimer ./cmd/adtech-reclaimer && \
    CGO_ENABLED=0 go build -trimpath -o /out/adtech-publisher ./cmd/adtech-publisher && \
    CGO_ENABLED=0 go build -trimpath -o /out/adtech-first-attempt-audit ./cmd/adtech-first-attempt-audit && \
    CGO_ENABLED=0 go build -trimpath -o /out/adtech-demo-evidence ./cmd/adtech-demo-evidence && \
    CGO_ENABLED=0 go build -trimpath -o /out/adtech-demo-console ./cmd/adtech-demo-console
FROM debian:bookworm-slim
COPY --from=build /out/ /usr/local/bin/
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/adtech-demo"]

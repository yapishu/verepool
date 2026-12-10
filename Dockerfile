FROM golang:1.25-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 go build -trimpath -o /out/verepool .

FROM debian:bookworm-slim
WORKDIR /app
COPY --from=build /out/verepool /usr/local/bin/verepool
USER 1000:1000
EXPOSE 8080
ENTRYPOINT ["verepool"]
CMD ["serve", "-addr", "0.0.0.0:8080"]

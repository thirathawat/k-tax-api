FROM golang:1.26.12-alpine@sha256:d8fb4fff81351d1107e8cf6e1e542e556dcb78bb55e70631c65813e4a4e685dd AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY main.go ./
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /k-tax-api .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /k-tax-api /k-tax-api
USER 65532:65532
ENV BIND_HOST=0.0.0.0
EXPOSE 8080
ENTRYPOINT ["/k-tax-api"]

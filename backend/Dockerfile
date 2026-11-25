FROM golang:1.27.4 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN GOTOOLCHAIN=local go mod download
COPY . .
RUN CGO_ENABLED=0 GOTOOLCHAIN=local go build -trimpath -mod=readonly -o /out/awsgempa .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/awsgempa /awsgempa
USER 65532:65532
EXPOSE 8000
ENTRYPOINT ["/awsgempa"]

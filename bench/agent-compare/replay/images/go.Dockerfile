FROM golang:1.27.3-bookworm@sha256:dc0963f32053e4bc451d24d87e3892d42d01021b61f093e98eb95c0352bb84b0
# Ein Image für alle Go-Zielrepos. Es enthält nur die Toolchain: Abhängigkeiten kommen aus einem nur lesbar
# eingehängten Modulcache (`replay f2p` füllt ihn vorher auf dem Host), der Build-Cache aus einem eigenen
# Verzeichnis je Platz. Der Container läuft ohne Netz.
ENV GOTOOLCHAIN=local GOFLAGS=-buildvcs=false

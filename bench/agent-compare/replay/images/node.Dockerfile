FROM node:22-slim@sha256:be979e5523c76fa4d5ca4ebd3099078f220aa47ec39c48ad5b5df9314debd6eb
# Image für die TypeScript-Läufe des Replays (vitest). Es enthält nur Node: node_modules liegen vorab auf dem Host
# (`replay f2p --ts` installiert sie je Sperrdatei mit `npm ci --ignore-scripts`, einzige Stelle mit Netz) und werden nur
# lesbar eingehängt. Der Testlauf hat kein Netz.
ENV NODE_ENV=test CI=1

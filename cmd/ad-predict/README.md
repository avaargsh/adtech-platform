# Offline CPU prediction CLI

```sh
go run ./cmd/ad-predict
go run ./cmd/ad-predict -mode artifact > model.json
go run ./cmd/ad-predict -mode score -artifact model.json -device mobile -placement feed -category grocery
```

Default report mode remains compatible. Artifact mode exports canonical JSON; score mode reads a bounded artifact and uses the versioned feature schema without training or loading a dataset. The outputs are pCTR, conditional pCVR and their product. Invalid inputs fail without a JSON result. Structural validation is not authenticity verification. Offline synthetic predictions only; no production serving or financial authority.

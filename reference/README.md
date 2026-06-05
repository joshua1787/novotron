# Legacy Node Reference

`legacy-node/` contains the original Node.js prototype. It is a behavioral
reference for the Go production system, especially the deterministic leakage
detectors, narrator fallback, digest shape, and seed scenarios.

Do not treat this folder as the production architecture. Port behavior from it;
do not preserve its storage or server structure.

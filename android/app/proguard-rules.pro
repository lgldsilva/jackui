# App-specific R8 rules. Libraries (OkHttp, Hilt/Dagger, Coil, Compose,
# DataStore, zxing) ship consumer rules; :core parses JSON through
# kotlinx.serialization's JsonElement API (no reflection), so nothing to keep yet.

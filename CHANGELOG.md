# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).


## [Unreleased]

### Added

- Add `ENDPOINT_SCHEME` (`--endpoint-scheme`) to choose `https` (the
  default) or `http` for requests to hardware endpoints such as BMCs and PDU
  controllers. An invalid value stops PCS at startup.

## [2.15.0] - 2026-11-30

### Changed

- Update Go module and CI tool dependencies.

### Fixed

- Default `init-postgres` to the latest migration instead of a hard-coded
  version, which caused a failed downgrade on every run after the first.
- Drop power cap tables in dependency order so downgrades below schema
  version 4 succeed.

## [2.14.0] - 2026-11-24

### Added

- Add optional JAWS PDU outlet monitoring, enabled with `JAWS_MONITOR`, with
  `JAWS_MONITOR_INTERVAL` and `JAWS_INSECURE_SKIP_VERIFY` settings. Outlets
  that cannot be reached are marked unavailable.

### Changed

- Track pending component state changes in memory until SMD accepts them,
  retrying failed SMD updates on later monitor cycles.
- Replace the external TRS library with a simplified local package.
- Update Go module, container image, and CI tool dependencies.

### Fixed

- Preserve cached power metadata when SMD refreshes fail or return invalid
  responses.
- Initialize HTTP clients with CA trust before starting workers to prevent TLS
  configuration races, CA updates require a restart
  ([#76](https://github.com/OpenCHAMI/power-control/issues/76)).

### Security

- Update `go-jose` and OpenTelemetry trace modules to address security
  advisories.

## [2.13.0] - 2026-10-29

### Added

- Add optional Tokensmith authentication and role-based authorization, with
  enforce, shadow, and off authorization modes and bundled access policies.
- Add Tokensmith service tokens for outbound SMD requests, with bootstrap-token
  or mTLS service identity authentication and automatic token refresh.

### Changed

- Remove unused Kafka, ZooKeeper, and hardware collector services from the
  developer Compose environments.
- Update Go module, container image, and CI tool dependencies.

### Fixed

- Allow power transitions to proceed when HSM locking is disabled.
- Distinguish missing storage records from backend failures, preserving 404
  responses and stopping workers safely when records are missing.
- Preserve tasks, locations, and task IDs in transition snapshots, and propagate
  etcd lookup and transition page-read errors.
- Preserve message length, object size, and size-check settings when the
  in-memory backend delegates to etcd storage logic.

### Security

- Fail startup when a configured JWKS endpoint cannot supply verification keys,
  instead of continuing with authentication disabled.

## [2.12.2] - 2026-10-08

### Fixed

- Pass the configured authenticated HTTP client to SMD reservation requests so
  they include the expected bearer token.
- Fix HSM provider access during power state updates.

### Changed

- Normalize the Go module path to lowercase: `github.com/openchami/power-control/v2`.
- Update Go module and build image dependencies.

## [2.12.1] - 2026-06-12

### Added

- Allow SMD metadata to be updated.

### Changed

- Consolidate multi-architecture container builds.
- Update Go module and image dependencies.

## [2.12.0] - 2026-01-21

### Added

- Added support for using an OAuth2 client to access SMD.

### Fixed

- Correct Redfish outlet information and scope handling.
- Fix ARM cross-compilation for release builds.

### Changed

- Update to the latest SMD and use the exec form for the container command.

## [2.11.1] - 2025-11-07

### Changed

- Update SMD container images.

## [2.11.0] - 2025-10-24

### Added

- Added a fake Vault drop-in credential store to set credentials from the environment.

## [2.10.0] - 2025-10-03

### Added

- Propagate PCS power state updates to SMD.

## [2.9.0] - 2025-09-26

### Update

- Updated image and module dependencies to latest versions
- Replaced a fair amount of redundant code with reference to new code built
  into the new hms-base module
- Update version of Go to v1.24
- Made several code changes due to upgrade to latest version of Go
- Fixed jq parsing issue when running local Snyk scans

### Added

- Add PostgreSQL storage for power status, power caps, transitions, and distributed locks.
- Add JWT authentication with JWKS URL configuration.
- Added support for pprof builds
- Add the `power-control-init` command.
### Changes

- Replace mux with chi router

### Security

- Update module dependencies related to hms-certs ( upstream CASMHMS-6408 )
- Updated vault override variables due to hms-certs update ( upstream CASMHMS-6408 )

### Fixed

- Distinguish missing storage records from backend errors without matching error messages,
  preserving 404 responses and safely stopping workers when records are missing ([#39](https://github.com/OpenCHAMI/power-control/issues/39)).
- Preserve tasks, locations, and task IDs in transition snapshots used for compare-and-set updates.
- Propagate etcd lookup and transition page-read errors instead of masking them.
- Fixed bug in CT tests related to race condition with compressed transitions ( upstream CASMHMS-6408 )
- Updated Swagger spec to indicate transition tasks only present if not yet compressed ( upstream CASMHMS-6408 )
- Fix compressed transition handling and its SQL default (upstream CASMHMS-6408).
- Include database migrations in the application image.

## [2.7.0] - 2025-1-22

### Fixed

- Images updated to use public base images and are pushed to a public repository
- Updated CI to run on GitHub without any HPE resources
- Renamed modules github.com/Cray-HPE/hms-power-control => github.com/OpenCHAMI/power-control
- Updated references to smd to point to the OpenCHAMI version
- Changed the release process to use goreleaser
- Fixed issue with aborted tasks state being overwritten
- Added support for storing large transitions in etcd ( from upstream )
- Changed to truncate long messages ( from upstream )
- Changed to page large transitions ( from upstream )
- Enable ARM builds
- Remove .version file

### Security

- Updated module dependencies ( from upstream )

## [2.6.0] - 2024-11-25

### Fixed

- Updated hms-trs-app-api vendor code (bug fixes and enhancements)
- Passed PCS's log level through to TRS to match PCS's
- Configured TRS to use connection pools for status requests to BMCs
- Renamed PCS_STATUS_HTTP_TIMEOUT to PCS_STATUS_TIMEOUT as it is not an
  http timeout
- Added PCS_MAX_IDLE_CONNS and PCS_MAX_IDLE_CONNS_PER_HOST env variables
  which allow overriding PCS's connection pool settings in TRS
- Added PCS_BASE_TRS_TASK_TIMEOUT env variable which allows the timeout
  for power transitions and capping to be configured
- The above variables are configurable on PCS's helm chart
- At PCS start time, log all env variables that were set
- Added PodName global to facilitate easier debug of log messages
- Log start and end of large batched requests to BMCs
- Fixed many resource leaks associated with making http requests and using TRS
- Update required version of Go to 1.23 to avoid
  https://github.com/golang/go/issues/59017

## [2.5.0] - 2024-10-25

### Changed
### Fixed

- Added ability to configure http status timeout and retries with
  PCS_STATUS_HTTP_TIMEOUT and PCS_STATUS_HTTP_RETRIES env variables
- Updated hms-trs-app-api vendor code to latest version
- Updated GoLang build version from 1.16 to 1.17 so that new vendor code compiles

## [2.4.1] - 2024-10-22

### Fixed

- CASMHMS-6287: Updated API spec to correctly reflect the possible return values for
  power transition operations, and to note that input values for power transition
  operations are not case sensitive.
- Fix broken docker-compose tests because of Github runner changes

### Changed

- CASMHMS-6287: Created `power_operation` and `transition_status` schemas in API spec
  to eliminate redundancies (no semantic change to spec).

## [2.4.0] - 2024-04-24

### Added

- Parse PowerConsumedWatts for any data type and intialize pcap min/max appropriately

## [2.3.0] - 2024-03-26

### Added

- CASMHMS-6156: Added `POST` requests for `/power-status` endpoint, to allow larger
  arguments to be specified.

## [2.2.0] - 2024-03-06

### Fixed

- CASMHMS-6146: Generate correct PowerCapURI for Olympus hardware

## [2.1.0] - 2023-02-27

### Removed

- CASMHMS-6131: Remove unused HSNBoard related code


## [2.0.0] - 2023-09-28

### Fixed

- CASMHMS-6058 - Reduced ETCD storage size of completed power cap tasks and transitions.
- CASMHMS-6058 - Made record expiration and the maximum number of completed records configurable.

## [1.10.0] - 2023-06-08

### Added

- CASMHMS-5995 - Functionality to utilize PowerMaps in HSM when available.

### Fixed

- CASMHMS-5998 - Memory leak in transitions and power-cap domain functions.
- CASMHMS-5996 - power-cap naming mismatch between snapshots and parsed HSM data.

## [1.9.0] - 2023-05-03

### Added

- CASMHMS-5952 - Add MgmtSwitch type components to power status.

## [1.8.0] - 2023-04-07

### Fixed

- CASMHMS-5967 - Remove node 'Ready' restriction for power capping.

## [1.7.0] - 2023-03-28

### Fixed

- CASMHMS-5919 - Fixed issue causing PCS hardware scan to hang.

### Changed

- Increased the log level of status API messages.

## [1.6.0] - 2023-02-28

### Fixed

- Fixed bug in CT tests that use multiple verify response functions

## [1.5.0] - 2023-02-07

### Fixed

- CASMHMS-5917 - Handles /v1/* as well as /*

## [1.4.0] - 2023-02-06

### Fixed

- CASMHMS-5887 - PCS power-status now shows management state 'Unavailable' when it can't communicate with controllers.

## [1.3.0] - 2023-01-31

### Fixed

- CASMHMS-5863 - PCS now reacquires component reservations when transitions get restarted.

## [1.2.0] - 2023-01-31

### Changed

- Updates to non-disruptive CT tests for production systems

## [1.1.0] - 2023-01-26

### Fixed

- CASMHMS-5903: Linting of language in API spec (no content changes); created this changelog file

## [1.0.0] - 2023-01-12

### Added

- Initial release.

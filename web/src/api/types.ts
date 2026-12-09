import type { components } from './schema';

type Schemas = components['schemas'];

export type ApiErrorBody = Schemas['Error'];
export type MfaMethod = Schemas['MfaMethod'];
export type MfaChallenge = Schemas['MfaChallenge'];
export type Branding = Schemas['Branding'];
export type AuthProviderKind = Schemas['AuthProviderKind'];
export type LoginProvider = Schemas['LoginProvider'];
export type Info = Schemas['Info'];
export type LoginRequest = Schemas['LoginRequest'];
export type MfaVerifyRequest = Schemas['MfaVerifyRequest'];
export type Me = Schemas['Me'];
export type UserRole = Schemas['UserRole'];
export type UserRealm = Schemas['UserRealm'];
export type Attributes = Schemas['Attributes'];
export type User = Schemas['User'];
export type CreateUserRequest = Schemas['CreateUserRequest'];
export type UpdateUserRequest = Schemas['UpdateUserRequest'];

export type MfaStatus = Schemas['MfaStatus'];
export type WebAuthnCredential = Schemas['WebAuthnCredential'];
export type TotpSetup = Schemas['TotpSetup'];

export type PolicyValues = Schemas['PolicyValues'];
export type PolicyValue = PolicyValues[string];
export type PolicyDefinition = Schemas['PolicyDefinition'];
export type PolicyScope = PolicyDefinition['scopes'][number];
export type SystemSettings = Schemas['SystemSettings'];
export type SsoMapping = Schemas['SsoMapping'];
export type Group = Schemas['Group'];
export type GroupInput = Schemas['GroupInput'];

export type Permission = Schemas['Permission'];
export type Role = Schemas['Role'];
export type RoleInput = Schemas['RoleInput'];
export type AuthProvider = Schemas['AuthProvider'];
export type AuthProviderInput = Schemas['AuthProviderInput'];
export type AuthProviderEndpoints = Schemas['AuthProviderEndpoints'];
export type ProviderTestResult = Schemas['ProviderTestResult'];
export type ApiKey = Schemas['ApiKey'];
export type ApiKeyCreated = Schemas['ApiKeyCreated'];
export type CreateApiKeyRequest = Schemas['CreateApiKeyRequest'];

export type ImageFamily = Schemas['ImageFamily'];
export type ImageStatus = Schemas['ImageStatus'];
export type PullProgress = Schemas['PullProgress'];
export type CompatWarning = Schemas['CompatWarning'];
export type GPUKind = Schemas['GPUKind'];
export type WorkspaceKind = Schemas['WorkspaceKind'];
export type BannerLevel = Schemas['BannerLevel'];
export type Banner = Schemas['Banner'];
export type ProfileMode = Schemas['ProfileMode'];
export type NetworkChoice = Schemas['NetworkChoice'];
export type ExecHook = Schemas['ExecHook'];
export type ExecHooks = Schemas['ExecHooks'];
export type LaunchFieldType = Schemas['LaunchFieldType'];
export type LaunchField = Schemas['LaunchField'];
export type RunOverride = Schemas['RunOverride'];
export type DockerNetwork = Schemas['DockerNetwork'];
export type Workspace = Schemas['Workspace'];
export type WorkspaceInput = Schemas['WorkspaceInput'];
export type RegistryEntry = Schemas['RegistryEntry'];
export type CatalogItem = Schemas['CatalogItem'];

export type SessionState = Schemas['SessionState'];
export type SessionAccess = Schemas['SessionAccess'];
export type SharingMode = Schemas['SharingMode'];
export type Session = Schemas['Session'];
export type CreateSessionRequest = Schemas['CreateSessionRequest'];
export type SessionEvent = Schemas['SessionEvent'];
export type ShareKind = Schemas['ShareKind'];
export type ShareMode = Schemas['ShareMode'];
export type Share = Schemas['Share'];
export type CreateShareRequest = Schemas['CreateShareRequest'];
export type ShareCreated = Schemas['ShareCreated'];
export type ShareRedeemed = Schemas['ShareRedeemed'];
export type SessionHistoryPage = Schemas['SessionHistoryPage'];
export type AdminSessionDetail = Schemas['AdminSessionDetail'];
export type Profile = Schemas['Profile'];

export type MappingScope = Schemas['MappingScope'];
export type MappingKind = Schemas['MappingKind'];
export type MappingVolume = Schemas['MappingVolume'];
export type MappingFile = Schemas['MappingFile'];
export type Mapping = Schemas['Mapping'];
export type MappingInput = Schemas['MappingInput'];
export type AuditEntry = Schemas['AuditEntry'];
export type AuditPage = Schemas['AuditPage'];
export type Stats = Schemas['Stats'];

/* ---------- Phase 3: security & compliance ---------- */

export type TestResult = Schemas['TestResult'];
export type UsagePeriod = Schemas['UsagePeriod'];
export type UsageLimit = Schemas['UsageLimit'];
export type UsageStatus = Schemas['UsageStatus'];

export type WebFilterAction = Schemas['WebFilterAction'];
export type WebFilterPolicy = Schemas['WebFilterPolicy'];
export type WebFilterPolicyInput = Schemas['WebFilterPolicyInput'];
export type WebFilterDecision = Schemas['WebFilterDecision'];
export type WebCategory = Schemas['WebCategory'];
export type WebCategoryInput = Schemas['WebCategoryInput'];
export type WebCategoryDetail = Schemas['WebCategoryDetail'];
export type WebCategoryImport = Schemas['WebCategoryImport'];
export type WebCategoryImportRequest = Schemas['WebCategoryImportRequest'];
export type WebCategoryList = Schemas['WebCategoryList'];

export type EgressGatewayKind = Schemas['EgressGatewayKind'];
export type EgressGatewayStatus = Schemas['EgressGatewayStatus'];
export type EgressGateway = Schemas['EgressGateway'];
export type EgressGatewayInput = Schemas['EgressGatewayInput'];
export type EgressChoice = Schemas['EgressChoice'];

export type RecordingStatus = Schemas['RecordingStatus'];
export type Recording = Schemas['Recording'];
export type RecordingPage = Schemas['RecordingPage'];
export type RecordingLink = Schemas['RecordingLink'];
export type RecordingStorage = Schemas['RecordingStorage'];
export type RecordingStorageInput = Schemas['RecordingStorageInput'];

export type SiemSinkKind = Schemas['SiemSinkKind'];
export type SiemSinkConfig = Schemas['SiemSinkConfig'];
export type SiemSink = Schemas['SiemSink'];
export type SiemSinkInput = Schemas['SiemSinkInput'];

export type UsageReportRow = Schemas['UsageReportRow'];
export type UsageReport = Schemas['UsageReport'];
export type ConcurrencyPoint = Schemas['ConcurrencyPoint'];
export type ConcurrencyReport = Schemas['ConcurrencyReport'];

export type DockerRuntime = Schemas['DockerRuntime'];
export type CommitRequest = Schemas['CommitRequest'];
export type ImageJob = Schemas['ImageJob'];

/* ---------- Phase 4: scale-out ---------- */

export type Labels = Schemas['Labels'];
export type SchedulerSettings = Schemas['SchedulerSettings'];
export type Replica = Schemas['Replica'];
export type ClusterInfo = Schemas['ClusterInfo'];
export type HostState = Schemas['HostState'];
export type HostGPU = Schemas['HostGPU'];
export type HostStatus = Schemas['HostStatus'];
export type Host = Schemas['Host'];
export type HostInput = Schemas['HostInput'];
export type HostImage = Schemas['HostImage'];
export type HostSession = Schemas['HostSession'];
export type HostDetail = Schemas['HostDetail'];
export type HostMetric = Schemas['HostMetric'];
export type JoinToken = Schemas['JoinToken'];
export type JoinTokenInput = Schemas['JoinTokenInput'];
export type JoinTokenCreated = Schemas['JoinTokenCreated'];
export type ZonePrepull = Schemas['ZonePrepull'];
export type Zone = Schemas['Zone'];
export type ZoneInput = Schemas['ZoneInput'];
export type ZoneChoice = Schemas['ZoneChoice'];
export type StagingConfig = Schemas['StagingConfig'];
export type StagingInput = Schemas['StagingInput'];
export type ProfileStorage = Schemas['ProfileStorage'];
export type ProfileStorageInput = Schemas['ProfileStorageInput'];
export type ProfileStorageKind = Schemas['ProfileStorageKind'];
export type StorageFieldType = Schemas['StorageFieldType'];
export type StorageField = Schemas['StorageField'];
export type StorageKind = Schemas['StorageKind'];
export type StorageKinds = Schemas['StorageKinds'];
export type StorageProvider = Schemas['StorageProvider'];
export type StorageProviderInput = Schemas['StorageProviderInput'];
export type StorageScope = Schemas['StorageScope'];
export type StorageMapping = Schemas['StorageMapping'];
export type StorageMappingInput = Schemas['StorageMappingInput'];
export type OAuthStart = Schemas['OAuthStart'];
export type MyStorage = Schemas['MyStorage'];
export type MyStorageProvider = MyStorage['providers'][number];
export type AutoscaleField = Schemas['AutoscaleField'];
export type AutoscaleKind = Schemas['AutoscaleKind'];
export type AutoscaleProvider = Schemas['AutoscaleProvider'];
export type AutoscaleProviderInput = Schemas['AutoscaleProviderInput'];
export type AutoscaleConfig = Schemas['AutoscaleConfig'];
export type AutoscaleConfigInput = Schemas['AutoscaleConfigInput'];
export type AutoscaleInstance = Schemas['AutoscaleInstance'];
export type AutoscalePreview = Schemas['AutoscalePreview'];
export type NoHostRejection = Schemas['NoHostRejection'];

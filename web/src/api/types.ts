import type { components } from './schema';

type Schemas = components['schemas'];

export type ApiErrorBody = Schemas['Error'];
export type Info = Schemas['Info'];
export type Me = Schemas['Me'];
export type Role = Schemas['Role'];
export type User = Schemas['User'];
export type CreateUserRequest = Schemas['CreateUserRequest'];
export type UpdateUserRequest = Schemas['UpdateUserRequest'];
export type PolicyValues = Schemas['PolicyValues'];
export type PolicyValue = PolicyValues[string];
export type PolicyDefinition = Schemas['PolicyDefinition'];
export type PolicyScope = PolicyDefinition['scopes'][number];
export type SystemSettings = Schemas['SystemSettings'];
export type Group = Schemas['Group'];
export type GroupInput = Schemas['GroupInput'];
export type ImageFamily = Schemas['ImageFamily'];
export type ImageStatus = Schemas['ImageStatus'];
export type PullProgress = Schemas['PullProgress'];
export type CompatWarning = Schemas['CompatWarning'];
export type Workspace = Schemas['Workspace'];
export type WorkspaceInput = Schemas['WorkspaceInput'];
export type RegistryEntry = Schemas['RegistryEntry'];
export type CatalogItem = Schemas['CatalogItem'];
export type SessionState = Schemas['SessionState'];
export type Session = Schemas['Session'];
export type CreateSessionRequest = Schemas['CreateSessionRequest'];

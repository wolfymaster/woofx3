import {
  type DeclaredResourceKind,
  MODULE_FILE_TEXT_LIMIT_BYTES,
  type ModuleFileContent,
  type ModuleFileEntry,
  type ModuleFileList,
  type ModuleItemType,
  type ModuleItemVersion,
  type ModuleRemovalAnswers,
  type ModuleRemovalPlan,
  type ModuleResourceUsage,
  type ModuleSetting,
  type ModuleSettingsResponse,
  type ModuleStorageUsage,
  type ResourceInstanceDefinition,
  type WidgetThemes,
} from "@woofx3/api";
import { resourceValueStorageKey } from "@woofx3/api/resource-values";
import type { SharedLogger } from "@woofx3/common/logging";
import { type EngineModule, listEngineModules, type ModuleProvenance, moduleProvenance } from "../engine-modules";
import { isSha256Hex } from "../guarded-download";
import { handArchiveToBarkloader, sendAlreadyInstalled, sendInstallFailed } from "../module-install";
import {
  ITEM_TYPE_TO_WIRE,
  type RemovalPlanBody,
  toItemVersion,
  toRemovalBody,
  toRemovalPlan,
} from "../module-removal";
import { declaredResourceKinds } from "../resource-kinds";
import { routeModule } from "./context";

/**
 * Ask barkloader to uninstall a module.
 *
 * A function rather than only a route method because `uninstallModule` calls
 * it too. Route methods run with `this` typed as the host, so a route module
 * cannot call its own siblings through `this`; shared behaviour has to be a
 * function both can reach.
 */
async function requestEngineModuleUninstall(
  barkloaderRequest: (path: string, init?: RequestInit) => Promise<Response>,
  logger: SharedLogger,
  name: string,
  context?: { clientId?: string; moduleKey?: string; answers?: ModuleRemovalAnswers }
): Promise<UninstallModuleResponse> {
  const clientId = context?.clientId;
  const moduleKey = context?.moduleKey;
  logger.info("Requesting engine module uninstall", { name, clientId, moduleKey });
  const params = new URLSearchParams();
  if (clientId) {
    params.set("client_id", clientId);
  }
  if (moduleKey) {
    params.set("module_key", moduleKey);
  }
  const qs = params.toString() ? `?${params.toString()}` : "";
  await barkloaderRequest(`/functions/${encodeURIComponent(name)}${qs}`, {
    method: "DELETE",
    ...(context?.answers ? { body: toRemovalBody(context.answers) } : {}),
  });
  logger.info("Engine module uninstall request acknowledged", { name, clientId, moduleKey });
  // Success/failure is delivered asynchronously via webhook
  // (module.deleted or module.delete_failed), both carrying moduleKey.
  return { requested: true };
}

/**
 * Barkloader's header carrying a file's size as its archive declares it.
 * Must match `ENTRY_SIZE_HEADER` in barkloader/app/src/routes/archives.rs.
 */
const ARCHIVE_ENTRY_SIZE_HEADER = "x-archive-entry-size";

/**
 * Where the zip a module was installed from is stored. The row records it as
 * `archiveKey`; a row written before that column was filled falls back to the
 * key barkloader stores every archive under, `archives/{moduleKey}.zip`.
 * Empty when neither is known.
 */
export function moduleArchiveKey(module: { archiveKey?: string; moduleKey?: string }): string {
  if (module.archiveKey) {
    return module.archiveKey;
  }
  return module.moduleKey ? `archives/${module.moduleKey}.zip` : "";
}

/**
 * Classifies a file read from a module archive for a read-only viewer.
 *
 * `bytes` holds at most `MODULE_FILE_TEXT_LIMIT_BYTES + 1` bytes: barkloader
 * caps the read, so a longer file arrives cut short and `declaredSize` is
 * what says how big it is. A file is text when its bytes are valid UTF-8 with
 * no NUL; a cut-off file is judged on the bytes that did arrive, ignoring a
 * multi-byte character the cap split in two.
 */
export function classifyModuleFile(path: string, bytes: Uint8Array, declaredSize: number): ModuleFileContent {
  const size = Math.max(declaredSize, bytes.byteLength);
  const truncated = size > MODULE_FILE_TEXT_LIMIT_BYTES;
  if (bytes.includes(0)) {
    return { path, size, kind: "binary" };
  }
  let content: string;
  try {
    content = new TextDecoder("utf-8", { fatal: true }).decode(bytes, { stream: truncated });
  } catch {
    return { path, size, kind: "binary" };
  }
  if (truncated) {
    return { path, size, kind: "too_large" };
  }
  return { path, size, kind: "text", content };
}

/** The installed module with this manifest-local id, or a thrown error naming the caller. */
async function findInstalledModule(
  db: { listModules(): Promise<Array<{ moduleId: string; archiveKey: string; moduleKey: string }>> },
  caller: string,
  moduleId: string
) {
  if (!moduleId) {
    throw new Error(`${caller}: moduleId is required`);
  }
  const modules = await db.listModules();
  const found = modules.find((m) => m.moduleId === moduleId);
  if (!found) {
    throw new Error(`${caller}: no module found for moduleId "${moduleId}"`);
  }
  return found;
}

/**
 * A `list` module setting is stored as a JSON array of row objects, which is
 * what barkloader hands the module's functions and the scene manager hands
 * its widgets; anything else would read as no rows.
 */
export function isListSettingValue(value: string): boolean {
  let parsed: unknown;
  try {
    parsed = JSON.parse(value);
  } catch {
    return false;
  }
  return Array.isArray(parsed) && parsed.every((row) => row !== null && typeof row === "object" && !Array.isArray(row));
}

import { parseInstanceSettings } from "../module-event-handlers";
import { readModuleCatalogFields } from "./helpers";
import type { UninstallModuleResponse } from "./types";

export const modulesRoutes = routeModule({
  async installModuleZip(
    fileName: string,
    zipBase64: string,
    context: { clientId: string; moduleKey?: string }
  ): Promise<{ success: boolean; message?: string; alreadyInstalled?: boolean }> {
    const clientId = context?.clientId;
    const moduleKey = context?.moduleKey;

    if (!clientId) {
      throw new Error("clientId is required to install a module");
    }

    this.logger.info("Installing module zip", { fileName, size: zipBase64.length, clientId, moduleKey });

    // Duplicate check: if the caller supplied a module_key, look it up first
    if (moduleKey) {
      const existing = await this.db.getModuleByModuleKey(moduleKey);
      if (existing) {
        this.logger.info("Module already installed, skipping upload", {
          clientId,
          moduleKey,
          moduleName: existing.name,
        });
        await sendAlreadyInstalled(this.webhookClient, existing, moduleKey, clientId);
        return { success: true, message: "Module already installed", alreadyInstalled: true };
      }
    }

    const zipBytes = Buffer.from(zipBase64, "base64");
    const formData = new FormData();
    formData.append("file", new File([zipBytes], fileName, { type: "application/zip" }));
    formData.append("client_id", clientId);
    if (moduleKey) {
      formData.append("module_key", moduleKey);
    }

    const response = await this.barkloaderRequest("/functions", {
      method: "POST",
      body: formData,
    });
    const json = (await response.json()) as { message?: string };
    this.logger.info("Module zip installed", { clientId, moduleKey, fileName, message: json.message });
    return { success: true, message: json.message ?? "Module uploaded" };
  },

  async installModuleFromUrl(
    downloadUrl: string,
    moduleKey: string,
    context: {
      clientId: string;
      moduleKey: string;
      name: string;
      version: string;
      source: "marketplace";
      marketplaceModuleId: string;
      /** Lowercase hex SHA-256 of the archive; the download is refused when it differs. */
      sha256?: string;
    }
  ): Promise<{ success: boolean; message?: string; alreadyInstalled?: boolean }> {
    const { clientId, name, version, source, marketplaceModuleId } = context;
    if (!clientId) {
      throw new Error("clientId is required to install a module");
    }
    if (!moduleKey) {
      throw new Error("moduleKey is required to install a module from URL");
    }
    const sha256 = context.sha256 === undefined ? undefined : String(context.sha256).toLowerCase();
    if (sha256 !== undefined && !isSha256Hex(sha256)) {
      throw new Error("sha256 must be 64 hex characters to install a module from URL");
    }
    // The URL comes from the caller, so it is fetched only through the
    // marketplace's guarded downloader: an engine with the marketplace off
    // has no download allow-list and fetches nothing.
    const marketplace = this.marketplace;
    if (!marketplace) {
      throw new Error("Marketplace installs are turned off on this engine (marketplaceUrl is blank)");
    }

    this.logger.info("Installing module from URL", {
      clientId,
      moduleKey,
      source,
      marketplaceModuleId,
      name,
      version,
    });

    const existing = await this.db.getModuleByModuleKey(moduleKey);
    if (existing) {
      this.logger.info("Module already installed, skipping fetch", {
        clientId,
        moduleKey,
        moduleName: existing.name,
      });
      await sendAlreadyInstalled(this.webhookClient, existing, moduleKey, clientId);
      return { success: true, message: "Module already installed", alreadyInstalled: true };
    }

    let archiveBytes: Uint8Array;
    try {
      archiveBytes = await marketplace.fetchArchive({ url: downloadUrl, sha256 });
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      this.logger.error("Marketplace fetch failed", { clientId, moduleKey, message });
      await sendInstallFailed(
        this.webhookClient,
        { moduleKey, name, version, error: `Failed to fetch marketplace archive: ${message}` },
        clientId
      );
      throw err;
    }

    const message = await handArchiveToBarkloader((path, init) => this.barkloaderRequest(path, init), this.logger, {
      bytes: archiveBytes,
      fileName: `${name}-${version}.zip`,
      clientId,
      moduleKey,
    });
    return { success: true, message };
  },

  async listEngineModules(): Promise<EngineModule[]> {
    return listEngineModules(this.db, this.logger);
  },

  async uninstallEngineModule(
    name: string,
    context?: { clientId?: string; moduleKey?: string }
  ): Promise<UninstallModuleResponse> {
    return requestEngineModuleUninstall((path, init) => this.barkloaderRequest(path, init), this.logger, name, context);
  },

  async getModules(query?: {
    taxonomy?: string;
    search?: string;
    installed?: boolean;
    page?: number;
    pageSize?: number;
  }): Promise<{
    modules: Array<{
      id: string;
      name: string;
      description: string;
      taxonomy: string[];
      version: string;
      author: string;
      isInstalled: boolean;
      iconUrl: string;
    }>;
    total: number;
    page: number;
    pageSize: number;
  }> {
    this.logger.info("Getting modules", { query });
    const dbModules = await this.db.listModules();
    this.logger.info("Got modules", { count: dbModules.length });
    const normalized = dbModules
      .filter((m) => !!m.name)
      .map((m) => {
        const { author, taxonomy } = readModuleCatalogFields(m.manifest);
        return {
          id: m.name,
          name: m.name,
          description: "",
          taxonomy,
          version: m.version ?? "",
          author,
          isInstalled: true,
          iconUrl: "",
        };
      });
    const page = query?.page || 1;
    const pageSize = query?.pageSize || 8;
    return {
      modules: normalized.slice((page - 1) * pageSize, page * pageSize),
      total: normalized.length,
      page,
      pageSize,
    };
  },

  async getModule(id: string): Promise<
    | ({
        id: string;
        name: string;
        description: string;
        taxonomy: string[];
        version: string;
        author: string;
        isInstalled: boolean;
        iconUrl: string;
      } & ModuleProvenance)
    | null
  > {
    const found = await this.db.getModuleByName(id);
    if (!found) return null;
    const { author, taxonomy } = readModuleCatalogFields(found.manifest);
    return {
      id: found.name,
      name: found.name,
      description: "",
      taxonomy,
      version: found.version,
      author,
      isInstalled: true,
      iconUrl: "",
      ...moduleProvenance(found),
    };
  },

  /**
   * Uninstall a module by its composite moduleKey
   * (`{moduleId}:{version}:{hash}`). moduleKey is the only stable
   * cross-version identifier the engine has — name + version isn't
   * unique across re-installs, and barkloader's filesystem identifier
   * shifts as the module's archive name changes. Resolving via
   * moduleKey here means the UI can stop guessing at engine-internal
   * names and pass the same moduleKey it stores in the catalog.
   *
   * `context.moduleKey` is preserved on the way to barkloader so the
   * eventual `module.deleted` / `module.delete_failed` webhook can be
   * correlated with the originating uninstall request.
   */
  async uninstallModule(
    moduleKey: string,
    answers?: ModuleRemovalAnswers,
    context?: { clientId?: string }
  ): Promise<UninstallModuleResponse> {
    if (!moduleKey) {
      throw new Error("uninstallModule: moduleKey is required");
    }
    const found = await this.db.getModuleByModuleKey(moduleKey);
    if (!found) {
      throw new Error(`uninstallModule: no module found for moduleKey "${moduleKey}"`);
    }
    return requestEngineModuleUninstall((path, init) => this.barkloaderRequest(path, init), this.logger, found.name, {
      ...(context ?? {}),
      moduleKey,
      answers,
    });
  },

  async planModuleRemoval(moduleKey: string): Promise<ModuleRemovalPlan> {
    const found = await this.db.getModuleByModuleKey(moduleKey);
    if (!found) {
      throw new Error(`planModuleRemoval: no module found for moduleKey "${moduleKey}"`);
    }
    const response = await this.barkloaderRequest(`/functions/${encodeURIComponent(found.name)}/removal-plan`);
    return toRemovalPlan((await response.json()) as RemovalPlanBody);
  },

  async listModuleItemVersions(moduleKey: string): Promise<ModuleItemVersion[]> {
    const found = await this.db.getModuleByModuleKey(moduleKey);
    if (!found) {
      throw new Error(`listModuleItemVersions: no module found for moduleKey "${moduleKey}"`);
    }
    return (await this.db.listModuleItemVersions(found.moduleId)).map(toItemVersion);
  },

  async swapModuleItemVersion(moduleKey: string, item: { type: ModuleItemType; id: string }): Promise<void> {
    const type = ITEM_TYPE_TO_WIRE[item.type];
    if (type === undefined) {
      throw new Error(`swapModuleItemVersion: "${item.type}" is not a kind of module item`);
    }
    const found = await this.db.getModuleByModuleKey(moduleKey);
    if (!found) {
      throw new Error(`swapModuleItemVersion: no module found for moduleKey "${moduleKey}"`);
    }
    await this.db.swapModuleItemVersion(found.moduleId, type, item.id);
  },

  /**
   * Returns every module_resources row owned by this module that is still
   * referenced by an external workflow, command, or other consumer. Keyed
   * by composite `moduleKey` so the UI does not need the engine UUID.
   */
  async checkModuleResourceUsage(moduleKey: string): Promise<ModuleResourceUsage[]> {
    if (!moduleKey) {
      throw new Error("checkModuleResourceUsage: moduleKey is required");
    }
    const found = await this.db.getModuleByModuleKey(moduleKey);
    if (!found) {
      throw new Error(`checkModuleResourceUsage: no module found for moduleKey "${moduleKey}"`);
    }
    return this.db.checkModuleResourceUsage(found.id);
  },

  /**
   * `moduleId` is the manifest-local module id (same id `ctx.module.id`
   * resolves to at runtime), not the composite moduleKey used for install/
   * uninstall. Listing a module with no registered settings returns an
   * empty array, not an error.
   */
  async getModuleSettings(moduleId: string): Promise<ModuleSettingsResponse> {
    const result = await this.db.listModuleSettings({ moduleId });
    return { settings: result.settings };
  },

  /**
   * `valueType` is fixed at install time from the manifest's `settings[].type`
   * and re-derived server-side here (defaulting to "string" only if no row
   * exists yet) — callers can change `value` but never `valueType`.
   */
  async updateModuleSetting(moduleId: string, key: string, value: string): Promise<ModuleSetting> {
    if (typeof value !== "string") {
      throw new Error("updateModuleSetting: value must be a string");
    }
    const existing = await this.db.listModuleSettings({ moduleId });
    const current = existing.settings.find((s) => s.key === key);
    const valueType = current?.valueType ?? "string";
    if (valueType === "list" && !isListSettingValue(value)) {
      throw new Error(`updateModuleSetting: ${key} is a list setting; value must be a JSON array of rows`);
    }
    return this.db.setModuleSetting({ moduleId, key, value, valueType });
  },

  /**
   * Returns the raw manifest JSON barkloader parsed and stored at install
   * time (`modules.manifest`) — the authoritative source for schema-level
   * declarations (`settings[]`, `resources[]`, etc.) that aren't otherwise
   * queryable. `moduleId` is the manifest-local module id, same as
   * `getModuleSettings`/`updateModuleSetting`, not the composite moduleKey.
   * Returns null if no module with that id is installed, or its stored
   * manifest fails to parse.
   */
  async getModuleManifest(moduleId: string): Promise<Record<string, unknown> | null> {
    const modules = await this.db.listModules();
    const found = modules.find((m) => m.moduleId === moduleId);
    if (!found?.manifest) {
      return null;
    }
    try {
      const parsed = JSON.parse(found.manifest);
      return parsed && typeof parsed === "object" ? (parsed as Record<string, unknown>) : null;
    } catch {
      return null;
    }
  },

  /**
   * Read from the zip the module was installed from, which barkloader keeps
   * beside the unpacked files, so this lists what was uploaded -- the README
   * and anything else the installer has no use for included.
   */
  async listModuleFiles(moduleId: string): Promise<ModuleFileList> {
    const found = await findInstalledModule(this.db, "listModuleFiles", moduleId);
    const archiveKey = moduleArchiveKey(found);
    if (!archiveKey) {
      return { available: false, files: [] };
    }
    const response = await this.barkloaderRequestOrNull(`/archives/files?key=${encodeURIComponent(archiveKey)}`);
    if (!response) {
      this.logger.warn("Module archive not found", { moduleId, archiveKey });
      return { available: false, files: [] };
    }
    const files = (await response.json()) as ModuleFileEntry[];
    return { available: true, files };
  },

  async getModuleFile(moduleId: string, path: string): Promise<ModuleFileContent> {
    if (typeof path !== "string" || !path) {
      throw new Error("getModuleFile: path is required");
    }
    const found = await findInstalledModule(this.db, "getModuleFile", moduleId);
    const archiveKey = moduleArchiveKey(found);
    const response = archiveKey
      ? await this.barkloaderRequestOrNull(
          `/archives/file?key=${encodeURIComponent(archiveKey)}&path=${encodeURIComponent(path)}`
        )
      : null;
    if (!response) {
      throw new Error(`file not found in module: ${path}`);
    }
    const bytes = new Uint8Array(await response.arrayBuffer());
    const declaredSize = Number(response.headers.get(ARCHIVE_ENTRY_SIZE_HEADER) ?? bytes.byteLength);
    return classifyModuleFile(path, bytes, Number.isFinite(declaredSize) ? declaredSize : bytes.byteLength);
  },

  async getModuleStorageUsage(): Promise<ModuleStorageUsage> {
    const usage = await this.db.getModuleStorageUsage();
    return { bytes: Number(usage.bytes) };
  },

  async listWidgetThemes(widgetCanonicalId: string): Promise<WidgetThemes> {
    if (typeof widgetCanonicalId !== "string" || widgetCanonicalId.split(":")[1] !== "widget") {
      throw new Error("listWidgetThemes: widgetCanonicalId must be `{moduleId}:widget:{id}`");
    }
    const response = await this.barkloaderRequest(`/themes?widget=${encodeURIComponent(widgetCanonicalId)}`);
    return (await response.json()) as WidgetThemes;
  },

  /**
   * Creates a runtime instance of a module-declared resource kind (e.g. a
   * user-defined counter). `moduleName` is the manifest-local module id,
   * same as `getModuleSettings`/`getModuleManifest`. `instanceId` is a
   * caller-chosen manifest-local id; combined with moduleName/kind it forms
   * the canonical id `{moduleName}:{kind}:{instanceId}`.
   *
   * `clientId` is injected automatically by the authenticated ApiSession
   * (see api-session.ts) so the resulting webhook event routes to the
   * right callback.
   */
  async createResourceInstance(
    moduleName: string,
    kind: string,
    instanceId: string,
    displayName: string,
    settings: Record<string, unknown>,
    context: { clientId: string }
  ): Promise<ResourceInstanceDefinition> {
    if (!settings || typeof settings !== "object" || Array.isArray(settings)) {
      throw new Error("createResourceInstance: settings must be an object");
    }
    const result = await this.db.createResourceInstance({
      moduleId: "",
      moduleName,
      kind,
      instanceId,
      displayName,
      connectionKind: "",
      connectionConfig: "",
      settingsJson: JSON.stringify(settings),
      requestContext: { clientId: context.clientId, moduleKey: "" },
    });
    return {
      id: result.instance.id,
      moduleId: result.instance.moduleId,
      moduleName: result.instance.moduleName,
      kind: result.instance.kind,
      instanceId: result.instance.instanceId,
      displayName: result.instance.displayName,
      canonicalId: result.instance.canonicalId,
      moduleKey: result.instance.moduleKey,
      settings: parseInstanceSettings(result.instance.settingsJson),
    };
  },

  /**
   * The current value of each resource instance, keyed by canonical id.
   *
   * Reads `state:<canonicalId>` in the owning module's storage, the key every
   * resource kind keeps its value under. The owning module is the canonical
   * id's first segment, which is also its storage namespace. An instance with
   * no value yet reads as `null`, the same answer a cleared session value
   * gives — callers show the kind's initial value for both.
   */
  async getResourceValues(canonicalIds: string[]): Promise<Record<string, unknown>> {
    if (!Array.isArray(canonicalIds)) {
      throw new Error("getResourceValues: canonicalIds must be an array");
    }
    const values: Record<string, unknown> = {};
    await Promise.all(
      canonicalIds.map(async (canonicalId) => {
        const moduleName = canonicalId.split(":")[0];
        if (!moduleName) {
          throw new Error(`getResourceValues: "${canonicalId}" is not a canonical id`);
        }
        const value = await this.db.getModuleStorageValue(moduleName, resourceValueStorageKey(canonicalId));
        values[canonicalId] = value ?? null;
      })
    );
    return values;
  },

  /**
   * Rename a resource instance, or change the settings it runs with. What it is
   * addressed by never changes, so everything holding its canonical id keeps
   * working. Fires `MODULE_RESOURCE_INSTANCE_UPDATED`.
   */
  async updateResourceInstance(
    canonicalId: string,
    displayName: string,
    settings: Record<string, unknown>,
    context: { clientId: string }
  ): Promise<ResourceInstanceDefinition> {
    if (!settings || typeof settings !== "object" || Array.isArray(settings)) {
      throw new Error("updateResourceInstance: settings must be an object");
    }
    const result = await this.db.updateResourceInstance({
      canonicalId,
      displayName,
      settingsJson: JSON.stringify(settings),
      requestContext: { clientId: context.clientId, moduleKey: "" },
    });
    return {
      id: result.instance.id,
      moduleId: result.instance.moduleId,
      moduleName: result.instance.moduleName,
      kind: result.instance.kind,
      instanceId: result.instance.instanceId,
      displayName: result.instance.displayName,
      canonicalId: result.instance.canonicalId,
      moduleKey: result.instance.moduleKey,
      settings: parseInstanceSettings(result.instance.settingsJson),
    };
  },

  /**
   * Deletes a resource instance by its canonical id
   * (`{moduleName}:{kind}:{instanceId}`). `clientId` is injected
   * automatically by the authenticated ApiSession.
   */
  async deleteResourceInstance(canonicalId: string, context: { clientId: string }): Promise<void> {
    await this.db.deleteResourceInstance({
      canonicalId,
      requestContext: { clientId: context.clientId, moduleKey: "" },
    });
  },

  async listResourceKinds(): Promise<DeclaredResourceKind[]> {
    return declaredResourceKinds(await this.db.listModules(), this.logger);
  },

  /**
   * Lists every resource instance across every installed module — backs
   * the Convex UI's periodic reconcile so its cache self-heals from the
   * engine's authoritative data instead of depending solely on webhook
   * delivery (see createResourceInstance/deleteResourceInstance above,
   * which fire the create/delete webhooks this list would otherwise be the
   * only way to recover from if one is ever missed or misresolved).
   */
  async listAllResourceInstances(): Promise<ResourceInstanceDefinition[]> {
    const response = await this.db.listAllResourceInstances({});
    return (response.instances ?? []).map((instance) => ({
      id: instance.id,
      moduleId: instance.moduleId,
      moduleName: instance.moduleName,
      kind: instance.kind,
      instanceId: instance.instanceId,
      displayName: instance.displayName,
      canonicalId: instance.canonicalId,
      moduleKey: instance.moduleKey,
      settings: parseInstanceSettings(instance.settingsJson),
    }));
  },

  /**
   * Resource instances owned by a single installed module, keyed by composite
   * `moduleKey`. Used by the UI RESOURCES tab so it can show engine-backed
   * rows even when a create webhook was missed. Optional `moduleName` falls
   * back when the composite key does not match the engine modules row
   * (reinstall hash drift, manual installs, etc.).
   */
  async listResourceInstancesForModule(moduleKey: string, moduleName?: string): Promise<ResourceInstanceDefinition[]> {
    if (!moduleKey && !moduleName) {
      throw new Error("listResourceInstancesForModule: moduleKey or moduleName is required");
    }

    let found = moduleKey ? await this.db.getModuleByModuleKey(moduleKey) : null;
    if (!found && moduleName) {
      found = await this.db.getModuleByName(moduleName);
    }
    if (!found && moduleKey) {
      const manifestId = moduleKey.split(":")[0];
      if (manifestId) {
        found = await this.db.getModuleByName(manifestId);
      }
    }
    if (!found) {
      throw new Error(
        `listResourceInstancesForModule: no module found for moduleKey "${moduleKey}"` +
          (moduleName ? ` / moduleName "${moduleName}"` : "")
      );
    }

    const response = await this.db.listResourceInstancesByModule(found.id);
    const resolvedKey = found.moduleKey || moduleKey || "";
    return (response.instances ?? []).map((instance) => ({
      id: instance.id,
      moduleId: instance.moduleId,
      moduleName: instance.moduleName,
      kind: instance.kind,
      instanceId: instance.instanceId,
      displayName: instance.displayName,
      canonicalId: instance.canonicalId,
      moduleKey: instance.moduleKey || resolvedKey,
      settings: parseInstanceSettings(instance.settingsJson),
    }));
  },
});

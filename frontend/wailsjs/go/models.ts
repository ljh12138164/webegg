export namespace chat {
	
	export class AccountUsage {
	    accountEmail: string;
	    messages3h: number;
	    messages24h: number;
	    messages7d: number;
	    toolCalls24h: number;
	    tokens24h: number;
	    errors24h: number;
	    totalMessages: number;
	    estimatedTokens: number;
	
	    static createFrom(source: any = {}) {
	        return new AccountUsage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.accountEmail = source["accountEmail"];
	        this.messages3h = source["messages3h"];
	        this.messages24h = source["messages24h"];
	        this.messages7d = source["messages7d"];
	        this.toolCalls24h = source["toolCalls24h"];
	        this.tokens24h = source["tokens24h"];
	        this.errors24h = source["errors24h"];
	        this.totalMessages = source["totalMessages"];
	        this.estimatedTokens = source["estimatedTokens"];
	    }
	}
	export class CategoryUsage {
	    name: string;
	    count: number;
	
	    static createFrom(source: any = {}) {
	        return new CategoryUsage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.count = source["count"];
	    }
	}
	export class PromptOption {
	    label: string;
	    description?: string;
	
	    static createFrom(source: any = {}) {
	        return new PromptOption(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.label = source["label"];
	        this.description = source["description"];
	    }
	}
	export class Message {
	    id: string;
	    role: string;
	    content: string;
	    thought?: string;
	    options?: PromptOption[];
	    attachments?: string[];
	    status: string;
	    // Go type: time
	    createdAt: any;
	    model?: string;
	    accountEmail?: string;
	    tool?: string;
	    arguments?: Record<string, any>;
	    result?: any;
	
	    static createFrom(source: any = {}) {
	        return new Message(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.role = source["role"];
	        this.content = source["content"];
	        this.thought = source["thought"];
	        this.options = this.convertValues(source["options"], PromptOption);
	        this.attachments = source["attachments"];
	        this.status = source["status"];
	        this.createdAt = this.convertValues(source["createdAt"], null);
	        this.model = source["model"];
	        this.accountEmail = source["accountEmail"];
	        this.tool = source["tool"];
	        this.arguments = source["arguments"];
	        this.result = source["result"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class Conversation {
	    id: string;
	    projectId: string;
	    provider: string;
	    title: string;
	    model?: string;
	    geminiUrl?: string;
	    profileId?: string;
	    accountEmail?: string;
	    geminiThreads?: Record<string, string>;
	    // Go type: time
	    createdAt: any;
	    // Go type: time
	    updatedAt: any;
	    archived?: boolean;
	    initialized: boolean;
	    messages: Message[];
	
	    static createFrom(source: any = {}) {
	        return new Conversation(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.projectId = source["projectId"];
	        this.provider = source["provider"];
	        this.title = source["title"];
	        this.model = source["model"];
	        this.geminiUrl = source["geminiUrl"];
	        this.profileId = source["profileId"];
	        this.accountEmail = source["accountEmail"];
	        this.geminiThreads = source["geminiThreads"];
	        this.createdAt = this.convertValues(source["createdAt"], null);
	        this.updatedAt = this.convertValues(source["updatedAt"], null);
	        this.archived = source["archived"];
	        this.initialized = source["initialized"];
	        this.messages = this.convertValues(source["messages"], Message);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class DayUsage {
	    date: string;
	    messages: number;
	    toolCalls: number;
	
	    static createFrom(source: any = {}) {
	        return new DayUsage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.date = source["date"];
	        this.messages = source["messages"];
	        this.toolCalls = source["toolCalls"];
	    }
	}
	export class Summary {
	    id: string;
	    projectId: string;
	    provider: string;
	    title: string;
	    model?: string;
	    profileId?: string;
	    accountEmail?: string;
	    accountKeys?: string[];
	    // Go type: time
	    updatedAt: any;
	    archived: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Summary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.projectId = source["projectId"];
	        this.provider = source["provider"];
	        this.title = source["title"];
	        this.model = source["model"];
	        this.profileId = source["profileId"];
	        this.accountEmail = source["accountEmail"];
	        this.accountKeys = source["accountKeys"];
	        this.updatedAt = this.convertValues(source["updatedAt"], null);
	        this.archived = source["archived"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class List {
	    active: Summary[];
	    archived: Summary[];
	
	    static createFrom(source: any = {}) {
	        return new List(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.active = this.convertValues(source["active"], Summary);
	        this.archived = this.convertValues(source["archived"], Summary);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class ModelUsage {
	    model: string;
	    messages: number;
	    toolCalls: number;
	    promptChars: number;
	    responseChars: number;
	    estimatedTokens: number;
	    errors: number;
	
	    static createFrom(source: any = {}) {
	        return new ModelUsage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.model = source["model"];
	        this.messages = source["messages"];
	        this.toolCalls = source["toolCalls"];
	        this.promptChars = source["promptChars"];
	        this.responseChars = source["responseChars"];
	        this.estimatedTokens = source["estimatedTokens"];
	        this.errors = source["errors"];
	    }
	}
	
	
	export class ToolUsage {
	    name: string;
	    category: string;
	    count: number;
	
	    static createFrom(source: any = {}) {
	        return new ToolUsage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.category = source["category"];
	        this.count = source["count"];
	    }
	}
	export class Usage {
	    conversations: number;
	    archivedCount: number;
	    messages: number;
	    toolCalls: number;
	    promptChars: number;
	    responseChars: number;
	    estimatedTokens: number;
	    errorCount: number;
	    tools: ToolUsage[];
	    categories: CategoryUsage[];
	    days: DayUsage[];
	    models: ModelUsage[];
	    accounts: AccountUsage[];
	
	    static createFrom(source: any = {}) {
	        return new Usage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.conversations = source["conversations"];
	        this.archivedCount = source["archivedCount"];
	        this.messages = source["messages"];
	        this.toolCalls = source["toolCalls"];
	        this.promptChars = source["promptChars"];
	        this.responseChars = source["responseChars"];
	        this.estimatedTokens = source["estimatedTokens"];
	        this.errorCount = source["errorCount"];
	        this.tools = this.convertValues(source["tools"], ToolUsage);
	        this.categories = this.convertValues(source["categories"], CategoryUsage);
	        this.days = this.convertValues(source["days"], DayUsage);
	        this.models = this.convertValues(source["models"], ModelUsage);
	        this.accounts = this.convertValues(source["accounts"], AccountUsage);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace config {
	
	export class BrowserProfile {
	    id: string;
	    name: string;
	    email?: string;
	    plan?: string;
	    createdAt: string;
	
	    static createFrom(source: any = {}) {
	        return new BrowserProfile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.email = source["email"];
	        this.plan = source["plan"];
	        this.createdAt = source["createdAt"];
	    }
	}
	export class Project {
	    id: string;
	    name: string;
	    path: string;
	    addedAt: string;
	
	    static createFrom(source: any = {}) {
	        return new Project(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.path = source["path"];
	        this.addedAt = source["addedAt"];
	    }
	}

}

export namespace host {
	
	export class ModelOption {
	    name: string;
	    description?: string;
	    selected: boolean;
	    disabled?: boolean;
	    disabledReason?: string;
	
	    static createFrom(source: any = {}) {
	        return new ModelOption(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.description = source["description"];
	        this.selected = source["selected"];
	        this.disabled = source["disabled"];
	        this.disabledReason = source["disabledReason"];
	    }
	}
	export class QuotaInfo {
	    plan?: string;
	    status?: string;
	    notice?: string;
	    resetAt?: string;
	    checkedAt?: string;
	    currentPercent: number;
	    hasCurrent?: boolean;
	    currentResetAt?: string;
	    weeklyPercent: number;
	    hasWeekly?: boolean;
	    weeklyResetAt?: string;
	    extraUsage?: string;
	    updatedText?: string;
	    source?: string;
	
	    static createFrom(source: any = {}) {
	        return new QuotaInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.plan = source["plan"];
	        this.status = source["status"];
	        this.notice = source["notice"];
	        this.resetAt = source["resetAt"];
	        this.checkedAt = source["checkedAt"];
	        this.currentPercent = source["currentPercent"];
	        this.hasCurrent = source["hasCurrent"];
	        this.currentResetAt = source["currentResetAt"];
	        this.weeklyPercent = source["weeklyPercent"];
	        this.hasWeekly = source["hasWeekly"];
	        this.weeklyResetAt = source["weeklyResetAt"];
	        this.extraUsage = source["extraUsage"];
	        this.updatedText = source["updatedText"];
	        this.source = source["source"];
	    }
	}
	export class WebToolOption {
	    name: string;
	    active: boolean;
	
	    static createFrom(source: any = {}) {
	        return new WebToolOption(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.active = source["active"];
	    }
	}
	export class Status {
	    state: string;
	    error?: string;
	    profileId?: string;
	    browserPath?: string;
	    profileDir?: string;
	    port?: number;
	    pid?: number;
	    url?: string;
	    lastSeen?: string;
	    hidden: boolean;
	    accountEmail?: string;
	    currentModel?: string;
	    models?: ModelOption[];
	    currentThinkingLevel?: string;
	    thinkingLevels?: ModelOption[];
	    quota: QuotaInfo;
	    webTools?: WebToolOption[];
	    attachments?: string[];
	
	    static createFrom(source: any = {}) {
	        return new Status(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.state = source["state"];
	        this.error = source["error"];
	        this.profileId = source["profileId"];
	        this.browserPath = source["browserPath"];
	        this.profileDir = source["profileDir"];
	        this.port = source["port"];
	        this.pid = source["pid"];
	        this.url = source["url"];
	        this.lastSeen = source["lastSeen"];
	        this.hidden = source["hidden"];
	        this.accountEmail = source["accountEmail"];
	        this.currentModel = source["currentModel"];
	        this.models = this.convertValues(source["models"], ModelOption);
	        this.currentThinkingLevel = source["currentThinkingLevel"];
	        this.thinkingLevels = this.convertValues(source["thinkingLevels"], ModelOption);
	        this.quota = this.convertValues(source["quota"], QuotaInfo);
	        this.webTools = this.convertValues(source["webTools"], WebToolOption);
	        this.attachments = source["attachments"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace main {
	
	export class ActivityStatus {
	    tool?: string;
	    time?: string;
	
	    static createFrom(source: any = {}) {
	        return new ActivityStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.tool = source["tool"];
	        this.time = source["time"];
	    }
	}
	export class ExtensionStatus {
	    connected: boolean;
	    lastSeen?: string;
	
	    static createFrom(source: any = {}) {
	        return new ExtensionStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.connected = source["connected"];
	        this.lastSeen = source["lastSeen"];
	    }
	}
	export class PendingApproval {
	    id: string;
	    tool: string;
	    summary: string;
	    createdAt: string;
	    expiresAt: string;
	
	    static createFrom(source: any = {}) {
	        return new PendingApproval(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.tool = source["tool"];
	        this.summary = source["summary"];
	        this.createdAt = source["createdAt"];
	        this.expiresAt = source["expiresAt"];
	    }
	}
	export class QuotaReport {
	    quota: host.QuotaInfo;
	    accountEmail?: string;
	    currentModel?: string;
	    accountUsage: chat.AccountUsage;
	    models: chat.ModelUsage[];
	
	    static createFrom(source: any = {}) {
	        return new QuotaReport(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.quota = this.convertValues(source["quota"], host.QuotaInfo);
	        this.accountEmail = source["accountEmail"];
	        this.currentModel = source["currentModel"];
	        this.accountUsage = this.convertValues(source["accountUsage"], chat.AccountUsage);
	        this.models = this.convertValues(source["models"], chat.ModelUsage);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class ServiceStatus {
	    running: boolean;
	    url: string;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new ServiceStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.running = source["running"];
	        this.url = source["url"];
	        this.error = source["error"];
	    }
	}
	export class Snapshot {
	    service: ServiceStatus;
	    extension: ExtensionStatus;
	    provider: ExtensionStatus;
	    host: host.Status;
	    activity: ActivityStatus;
	    projects: config.Project[];
	    profiles: config.BrowserProfile[];
	    activeProfileId: string;
	    tokenConfigured: boolean;
	    automationMode: string;
	    toolCallLimit: number;
	    autoHideHost: boolean;
	    pendingApprovals: PendingApproval[];
	    usage: chat.Usage;
	    toolCount: number;
	
	    static createFrom(source: any = {}) {
	        return new Snapshot(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.service = this.convertValues(source["service"], ServiceStatus);
	        this.extension = this.convertValues(source["extension"], ExtensionStatus);
	        this.provider = this.convertValues(source["provider"], ExtensionStatus);
	        this.host = this.convertValues(source["host"], host.Status);
	        this.activity = this.convertValues(source["activity"], ActivityStatus);
	        this.projects = this.convertValues(source["projects"], config.Project);
	        this.profiles = this.convertValues(source["profiles"], config.BrowserProfile);
	        this.activeProfileId = source["activeProfileId"];
	        this.tokenConfigured = source["tokenConfigured"];
	        this.automationMode = source["automationMode"];
	        this.toolCallLimit = source["toolCallLimit"];
	        this.autoHideHost = source["autoHideHost"];
	        this.pendingApprovals = this.convertValues(source["pendingApprovals"], PendingApproval);
	        this.usage = this.convertValues(source["usage"], chat.Usage);
	        this.toolCount = source["toolCount"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}


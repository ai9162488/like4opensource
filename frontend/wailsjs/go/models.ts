export namespace feed {
	
	export class Event {
	    // Go type: time
	    At: any;
	    UID: string;
	    Name: string;
	    Kind: string;
	    Target: string;
	    Note: string;
	    Amount: number;
	    Type: string;
	
	    static createFrom(source: any = {}) {
	        return new Event(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.At = this.convertValues(source["At"], null);
	        this.UID = source["UID"];
	        this.Name = source["Name"];
	        this.Kind = source["Kind"];
	        this.Target = source["Target"];
	        this.Note = source["Note"];
	        this.Amount = source["Amount"];
	        this.Type = source["Type"];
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

export namespace l4l {
	
	export class Profile {
	    Username: string;
	    Balance: number;
	    Currency: string;
	
	    static createFrom(source: any = {}) {
	        return new Profile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.Username = source["Username"];
	        this.Balance = source["Balance"];
	        this.Currency = source["Currency"];
	    }
	}

}

export namespace main {
	
	export class AccountView {
	    uid: string;
	    name: string;
	    login: string;
	    secret: string;
	    proxyLabel: string;
	    hasProxy: boolean;
	    isPage: boolean;
	    enabled: boolean;
	    kinds: string[];
	    dailyCap?: number;
	    // Go type: time
	    addedAt: any;
	    // Go type: time
	    checkedAt: any;
	    unverified: boolean;
	    state: string;
	    note: string;
	    currentKind: string;
	    currentTarget: string;
	    progress: number;
	    earnedToday: number;
	    jobsToday: number;
	    // Go type: time
	    waitUntil: any;
	    active: boolean;
	
	    static createFrom(source: any = {}) {
	        return new AccountView(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.uid = source["uid"];
	        this.name = source["name"];
	        this.login = source["login"];
	        this.secret = source["secret"];
	        this.proxyLabel = source["proxyLabel"];
	        this.hasProxy = source["hasProxy"];
	        this.isPage = source["isPage"];
	        this.enabled = source["enabled"];
	        this.kinds = source["kinds"];
	        this.dailyCap = source["dailyCap"];
	        this.addedAt = this.convertValues(source["addedAt"], null);
	        this.checkedAt = this.convertValues(source["checkedAt"], null);
	        this.unverified = source["unverified"];
	        this.state = source["state"];
	        this.note = source["note"];
	        this.currentKind = source["currentKind"];
	        this.currentTarget = source["currentTarget"];
	        this.progress = source["progress"];
	        this.earnedToday = source["earnedToday"];
	        this.jobsToday = source["jobsToday"];
	        this.waitUntil = this.convertValues(source["waitUntil"], null);
	        this.active = source["active"];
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
	export class PreviewLine {
	    no: number;
	    uid: string;
	    name: string;
	    login: string;
	    proxyLabel: string;
	    result: string;
	    err: string;
	    note: string;
	
	    static createFrom(source: any = {}) {
	        return new PreviewLine(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.no = source["no"];
	        this.uid = source["uid"];
	        this.name = source["name"];
	        this.login = source["login"];
	        this.proxyLabel = source["proxyLabel"];
	        this.result = source["result"];
	        this.err = source["err"];
	        this.note = source["note"];
	    }
	}
	export class AddSummary {
	    added: number;
	    already: number;
	    skipped: number;
	    sent: number;
	    accepted: number;
	    alreadyOnSite: number;
	    invalid: string[];
	    frozen: boolean;
	    sendErr: string;
	    lines: PreviewLine[];
	
	    static createFrom(source: any = {}) {
	        return new AddSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.added = source["added"];
	        this.already = source["already"];
	        this.skipped = source["skipped"];
	        this.sent = source["sent"];
	        this.accepted = source["accepted"];
	        this.alreadyOnSite = source["alreadyOnSite"];
	        this.invalid = source["invalid"];
	        this.frozen = source["frozen"];
	        this.sendErr = source["sendErr"];
	        this.lines = this.convertValues(source["lines"], PreviewLine);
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
	
	export class UpdateState {
	    phase: string;
	    version: string;
	    mandatory: boolean;
	    inFlight: number;
	    percent: number;
	    retryInSec: number;
	    doneBytes: number;
	    totalBytes: number;
	    restart: string[];
	
	    static createFrom(source: any = {}) {
	        return new UpdateState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.phase = source["phase"];
	        this.version = source["version"];
	        this.mandatory = source["mandatory"];
	        this.inFlight = source["inFlight"];
	        this.percent = source["percent"];
	        this.retryInSec = source["retryInSec"];
	        this.doneBytes = source["doneBytes"];
	        this.totalBytes = source["totalBytes"];
	        this.restart = source["restart"];
	    }
	}
	export class UIState {
	    version: string;
	    connected: boolean;
	    profile: l4l.Profile;
	    settings: vault.Settings;
	    accounts: AccountView[];
	    today: vault.DayStats;
	    running: boolean;
	    globalBlock: string;
	    // Go type: time
	    blockUntil: any;
	    feed: feed.Event[];
	    refused: boolean;
	    update?: selfupdate.Release;
	    updateState?: UpdateState;
	
	    static createFrom(source: any = {}) {
	        return new UIState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.version = source["version"];
	        this.connected = source["connected"];
	        this.profile = this.convertValues(source["profile"], l4l.Profile);
	        this.settings = this.convertValues(source["settings"], vault.Settings);
	        this.accounts = this.convertValues(source["accounts"], AccountView);
	        this.today = this.convertValues(source["today"], vault.DayStats);
	        this.running = source["running"];
	        this.globalBlock = source["globalBlock"];
	        this.blockUntil = this.convertValues(source["blockUntil"], null);
	        this.feed = this.convertValues(source["feed"], feed.Event);
	        this.refused = source["refused"];
	        this.update = this.convertValues(source["update"], selfupdate.Release);
	        this.updateState = this.convertValues(source["updateState"], UpdateState);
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

export namespace netx {
	
	export class ProbeResult {
	    IP: string;
	    Country: string;
	    Latency: number;
	
	    static createFrom(source: any = {}) {
	        return new ProbeResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.IP = source["IP"];
	        this.Country = source["Country"];
	        this.Latency = source["Latency"];
	    }
	}

}

export namespace selfupdate {
	
	export class Generation {
	    name: string;
	    from: string;
	
	    static createFrom(source: any = {}) {
	        return new Generation(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.from = source["from"];
	    }
	}
	export class Release {
	    version: string;
	    url: string;
	    sha256: string;
	    notes: string;
	    min_version: string;
	    generations: Generation[];
	
	    static createFrom(source: any = {}) {
	        return new Release(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.version = source["version"];
	        this.url = source["url"];
	        this.sha256 = source["sha256"];
	        this.notes = source["notes"];
	        this.min_version = source["min_version"];
	        this.generations = this.convertValues(source["generations"], Generation);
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

export namespace vault {
	
	export class DayStats {
	    total: number;
	    done: number;
	    failed: number;
	    skipped: number;
	    byHour: number[];
	    byUid: Record<string, number>;
	    jobsByUid: Record<string, number>;
	
	    static createFrom(source: any = {}) {
	        return new DayStats(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.total = source["total"];
	        this.done = source["done"];
	        this.failed = source["failed"];
	        this.skipped = source["skipped"];
	        this.byHour = source["byHour"];
	        this.byUid = source["byUid"];
	        this.jobsByUid = source["jobsByUid"];
	    }
	}
	export class Settings {
	    apiToken: string;
	    theme: string;
	    parallel: number;
	    delayMinSec: number;
	    delayMaxSec: number;
	    dailyCap: number;
	    kinds: string[];
	    proxyFallback: string;
	
	    static createFrom(source: any = {}) {
	        return new Settings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.apiToken = source["apiToken"];
	        this.theme = source["theme"];
	        this.parallel = source["parallel"];
	        this.delayMinSec = source["delayMinSec"];
	        this.delayMaxSec = source["delayMaxSec"];
	        this.dailyCap = source["dailyCap"];
	        this.kinds = source["kinds"];
	        this.proxyFallback = source["proxyFallback"];
	    }
	}

}


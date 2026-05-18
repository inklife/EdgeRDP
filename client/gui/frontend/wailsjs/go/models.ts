export namespace main {
	
	export class Config {
	    server_domain: string;
	    subdomain: string;
	    password: string;
	    tunnel_port: number;
	    api_scheme: string;
	    http_fallback_port: number;
	    local_rdp: string;
	    admin_address: string;
	    log_level: string;
	    pool_size: number;
	    auto_start: boolean;
	    update_url: string;
	    update_follow_server_domain: boolean;
	    auto_check_update?: boolean;
	    last_update_check: string;
	
	    static createFrom(source: any = {}) {
	        return new Config(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.server_domain = source["server_domain"];
	        this.subdomain = source["subdomain"];
	        this.password = source["password"];
	        this.tunnel_port = source["tunnel_port"];
	        this.api_scheme = source["api_scheme"];
	        this.http_fallback_port = source["http_fallback_port"];
	        this.local_rdp = source["local_rdp"];
	        this.admin_address = source["admin_address"];
	        this.log_level = source["log_level"];
	        this.pool_size = source["pool_size"];
	        this.auto_start = source["auto_start"];
	        this.update_url = source["update_url"];
	        this.update_follow_server_domain = source["update_follow_server_domain"];
	        this.auto_check_update = source["auto_check_update"];
	        this.last_update_check = source["last_update_check"];
	    }
	}
	export class AppState {
	    config: Config;
	    config_exists: boolean;
	    app_dir: string;
	    config_path: string;
	    agent_path: string;
	    rdp_address: string;
	    connected: boolean;
	    service_status: string;
	    runtime_status: string;
	    log_path: string;
	    last_error: string;
	    version: string;
	    agent_version: string;
	    windows_user: string;
	    local_rdp_ready: boolean;
	    local_rdp_message: string;
	
	    static createFrom(source: any = {}) {
	        return new AppState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.config = this.convertValues(source["config"], Config);
	        this.config_exists = source["config_exists"];
	        this.app_dir = source["app_dir"];
	        this.config_path = source["config_path"];
	        this.agent_path = source["agent_path"];
	        this.rdp_address = source["rdp_address"];
	        this.connected = source["connected"];
	        this.service_status = source["service_status"];
	        this.runtime_status = source["runtime_status"];
	        this.log_path = source["log_path"];
	        this.last_error = source["last_error"];
	        this.version = source["version"];
	        this.agent_version = source["agent_version"];
	        this.windows_user = source["windows_user"];
	        this.local_rdp_ready = source["local_rdp_ready"];
	        this.local_rdp_message = source["local_rdp_message"];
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
	
	export class SaveConfigRequest {
	    config: Config;
	
	    static createFrom(source: any = {}) {
	        return new SaveConfigRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.config = this.convertValues(source["config"], Config);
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
	export class UpdateManifest {
	    version: string;
	    channel: string;
	    platform: string;
	    url: string;
	    sha256: string;
	    size: number;
	    notes: string;
	    signature: string;
	    published_at: string;
	
	    static createFrom(source: any = {}) {
	        return new UpdateManifest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.version = source["version"];
	        this.channel = source["channel"];
	        this.platform = source["platform"];
	        this.url = source["url"];
	        this.sha256 = source["sha256"];
	        this.size = source["size"];
	        this.notes = source["notes"];
	        this.signature = source["signature"];
	        this.published_at = source["published_at"];
	    }
	}
	export class UpdateSettingsRequest {
	    update_url: string;
	    update_follow_server_domain: boolean;
	    auto_check_update: boolean;
	
	    static createFrom(source: any = {}) {
	        return new UpdateSettingsRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.update_url = source["update_url"];
	        this.update_follow_server_domain = source["update_follow_server_domain"];
	        this.auto_check_update = source["auto_check_update"];
	    }
	}
	export class UpdateState {
	    current_version: string;
	    available: boolean;
	    manifest?: UpdateManifest;
	    update_url: string;
	    auto_check_enabled: boolean;
	    last_check: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new UpdateState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.current_version = source["current_version"];
	        this.available = source["available"];
	        this.manifest = this.convertValues(source["manifest"], UpdateManifest);
	        this.update_url = source["update_url"];
	        this.auto_check_enabled = source["auto_check_enabled"];
	        this.last_check = source["last_check"];
	        this.message = source["message"];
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


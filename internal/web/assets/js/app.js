(function () {
  "use strict";

  function readCookie(name) {
    var prefix = name + "=";
    var parts = document.cookie.split(";");
    for (var i = 0; i < parts.length; i++) {
      var c = parts[i].trim();
      if (c.indexOf(prefix) === 0) {
        return decodeURIComponent(c.slice(prefix.length));
      }
    }
    return "";
  }

  function applyThemeClass(isDark) {
    var root = document.documentElement;
    if (isDark) {
      root.classList.add("dark");
    } else {
      root.classList.remove("dark");
    }
  }

  window.isDarkTheme = function () {
    return document.documentElement.classList.contains("dark");
  };

  window.toggleTheme = function () {
    var nextDark = !document.documentElement.classList.contains("dark");
    applyThemeClass(nextDark);
    document.cookie =
      "scoring_theme=" +
      (nextDark ? "dark" : "light") +
      "; Path=/; Max-Age=31536000; SameSite=Lax";
    window.dispatchEvent(
      new CustomEvent("themechange", { detail: { dark: nextDark } })
    );
    return nextDark;
  };

  function getCSRFToken() {
    var meta = document.querySelector('meta[name="csrf-token"]');
    if (meta && meta.content) {
      return meta.content;
    }
    return readCookie("scoring_csrf");
  }

  function emitToast(message, type) {
    if (!message) return;
    window.dispatchEvent(
      new CustomEvent("showToast", {
        detail: { message: message, type: type || "info" },
      })
    );
  }

  document.addEventListener("htmx:configRequest", function (evt) {
    var verb = (evt.detail.verb || "GET").toUpperCase();
    if (verb !== "GET" && verb !== "HEAD" && verb !== "OPTIONS") {
      var token = getCSRFToken();
      if (token) {
        evt.detail.headers["X-CSRF-Token"] = token;
      }
    }
  });

  document.addEventListener("htmx:beforeSwap", function (evt) {
    if (evt.detail.xhr && evt.detail.xhr.status === 422) {
      var ct = (evt.detail.xhr.getResponseHeader("Content-Type") || "").toLowerCase();
      if (ct.indexOf("text/html") !== -1) {
        evt.detail.shouldSwap = true;
        evt.detail.isError = false;
      }
    }
  });

  document.addEventListener("htmx:responseError", function (evt) {
    var xhr = evt.detail.xhr;
    if (!xhr || xhr.status === 422) return;
    if (xhr.status === 401 && xhr.getResponseHeader("HX-Redirect")) return;
    var msg = (xhr.responseText || "").trim();
    if (!msg || msg.length > 180 || msg.indexOf("<") !== -1) {
      msg = "Request failed (HTTP " + xhr.status + ")";
    }
    emitToast(msg, "error");
  });

  document.addEventListener("htmx:afterSwap", function (evt) {
    var target = evt.detail && evt.detail.target;
    if (target && target.id === "configure-container") {
      if (target.querySelector("#validation-preview")) {
        window.dispatchEvent(new CustomEvent("workspace:configured"));
        target.scrollIntoView({ behavior: "smooth", block: "start" });
      }
    }
  });

  document.addEventListener("click", async function (event) {
    var pasteBtn = event.target.closest("[data-paste-target]");
    if (pasteBtn) {
      var pasteInput = document.getElementById(pasteBtn.getAttribute("data-paste-target"));
      if (!pasteInput) return;
      if (!navigator.clipboard || !navigator.clipboard.readText) {
        pasteInput.focus();
        return;
      }
      try {
        var text = (await navigator.clipboard.readText()).trim();
        if (text) {
          pasteInput.value = text;
          pasteInput.dispatchEvent(new Event("input", { bubbles: true }));
        }
        pasteInput.focus();
      } catch (_) {
        pasteInput.focus();
      }
      return;
    }

    var clearBtn = event.target.closest("[data-clear-target]");
    if (clearBtn) {
      var clearInput = document.getElementById(clearBtn.getAttribute("data-clear-target"));
      if (!clearInput) return;
      clearInput.value = "";
      clearInput.dispatchEvent(new Event("input", { bubbles: true }));
      clearInput.focus();
      return;
    }

    var copyBtn = event.target.closest("[data-copy-text]");
    if (copyBtn) {
      var val = copyBtn.getAttribute("data-copy-text") || "";
      if (!val || !navigator.clipboard || !navigator.clipboard.writeText) return;
      try {
        await navigator.clipboard.writeText(val);
        emitToast("Copied " + val, "success");
      } catch (_) {
        // Ignore clipboard denial
      }
    }
  });

  document.addEventListener("alpine:init", function () {
    Alpine.data("toastManager", function () {
      return {
        toasts: [],
        nextId: 1,
        init: function () {
          var self = this;
          window.addEventListener("showToast", function (e) {
            var detail = e.detail || {};
            var msg =
              typeof detail === "string"
                ? detail
                : detail.message || detail.value || "";
            if (!msg) return;
            var type = detail.type || "info";
            var id = self.nextId++;
            self.toasts.push({ id: id, message: msg, type: type });
            setTimeout(function () {
              self.dismiss(id);
            }, 4500);
          });
        },
        dismiss: function (id) {
          this.toasts = this.toasts.filter(function (t) {
            return t.id !== id;
          });
        },
      };
    });

    Alpine.data("scrapeConfigurator", function (scriptId) {
      var cfg = {};
      var el = document.getElementById(scriptId);
      if (el && el.textContent) {
        try {
          cfg = JSON.parse(el.textContent);
        } catch (err) {
          console.error("Failed to parse configurator payload", err);
        }
      }

      var groups = Array.isArray(cfg.groups) ? cfg.groups : [];
      var metricMap = {};
      for (var gi = 0; gi < groups.length; gi++) {
        var gMetrics = groups[gi].metrics || [];
        for (var mi = 0; mi < gMetrics.length; mi++) {
          metricMap[gMetrics[mi].key] = gMetrics[mi];
        }
      }

      return {
        uploadID: cfg.upload_id || "",
        sheet: cfg.selected_sheet || "",
        mbColumn: cfg.mb_column || "",
        nazivColumn: cfg.naziv_column || "",
        currency: cfg.currency || "EUR",
        availableYears: Array.isArray(cfg.available_years)
          ? cfg.available_years
          : [],
        selectedYears: Array.isArray(cfg.selected_years)
          ? cfg.selected_years.slice()
          : [],
        selectedCategories: Array.isArray(cfg.selected_categories)
          ? cfg.selected_categories.slice()
          : [],
        groups: groups,
        metricMap: metricMap,
        enrichOriginal: Boolean(cfg.enrich_original),
        includeDerived: Boolean(cfg.include_derived),
        includeDerivedTouched: Boolean(cfg.include_derived_touched),
        forceFresh: Boolean(cfg.force_fresh),
        emailEnabled: Boolean(cfg.email_enabled),
        emailRecipients: cfg.email_recipients || "",
        emailOnSuccess:
          cfg.email_on_success !== undefined
            ? Boolean(cfg.email_on_success)
            : true,
        emailOnFailure:
          cfg.email_on_failure !== undefined
            ? Boolean(cfg.email_on_failure)
            : true,
        emailOnCancel: Boolean(cfg.email_on_cancel),
        smtpConfigured: Boolean(cfg.smtp_configured),
        metricSearch: "",
        selectedOnly: false,
        showAllSelectedTags: false,
        activeGroup: groups.length > 0 ? groups[0].name : "All",
        savePresetOpen: false,
        presetName: "",
        etaTimer: null,
        etaAbort: null,
        etaLoading: false,

        _onValidationUpdated: null,
        _onApplyPreset: null,

        init: function () {
          var self = this;
          if (!this.emailRecipients) {
            try {
              var savedRecipients = localStorage.getItem("scoring_last_email_recipients");
              if (savedRecipients) {
                this.emailRecipients = savedRecipients;
              }
            } catch (_) {}
          }
          this.$watch("emailRecipients", function (val) {
            try {
              var trimmed = (val || "").trim();
              if (trimmed) {
                localStorage.setItem("scoring_last_email_recipients", trimmed);
              } else {
                localStorage.removeItem("scoring_last_email_recipients");
              }
            } catch (_) {}
          });
          this._onValidationUpdated = function (e) {
            var d = e.detail || {};
            if (d.sheet !== undefined) self.sheet = d.sheet;
            if (d.mb_column !== undefined) self.mbColumn = d.mb_column;
            if (d.naziv_column !== undefined) self.nazivColumn = d.naziv_column;
          };
          this._onApplyPreset = function (e) {
            if (e.detail) {
              self.applyPreset(e.detail);
            }
          };
          window.addEventListener("validation-updated", this._onValidationUpdated);
          window.addEventListener("apply-preset", this._onApplyPreset);
        },

        destroy: function () {
          if (this._onValidationUpdated) {
            window.removeEventListener("validation-updated", this._onValidationUpdated);
          }
          if (this._onApplyPreset) {
            window.removeEventListener("apply-preset", this._onApplyPreset);
          }
          if (this.etaTimer) {
            clearTimeout(this.etaTimer);
            this.etaTimer = null;
          }
          if (this.etaAbort) {
            this.etaAbort.abort();
            this.etaAbort = null;
          }
        },

        metricInfo: function (key) {
          return (
            this.metricMap[key] || {
              key: key,
              english_name: key,
              tooltip: "",
              source: "",
            }
          );
        },

        hasYear: function (y) {
          return this.selectedYears.indexOf(y) !== -1;
        },

        syncDerivedDefault: function () {
          if (!this.includeDerivedTouched) {
            this.includeDerived = this.selectedYears.length >= 2;
          }
        },

        toggleYear: function (y) {
          var idx = this.selectedYears.indexOf(y);
          if (idx === -1) {
            this.selectedYears.push(y);
            this.selectedYears.sort(function (a, b) {
              return b - a;
            });
          } else {
            this.selectedYears.splice(idx, 1);
          }
          this.syncDerivedDefault();
        },

        setLastYears: function (n) {
          this.selectedYears = this.availableYears.slice(0, n);
          this.syncDerivedDefault();
        },

        selectAllYears: function () {
          this.selectedYears = this.availableYears.slice();
          this.syncDerivedDefault();
        },

        clearYears: function () {
          this.selectedYears = [];
          this.syncDerivedDefault();
        },

        hasCategory: function (key) {
          return this.selectedCategories.indexOf(key) !== -1;
        },

        toggleCategory: function (key) {
          var idx = this.selectedCategories.indexOf(key);
          if (idx === -1) {
            this.selectedCategories.push(key);
          } else {
            this.selectedCategories.splice(idx, 1);
          }
          this.scheduleETA();
        },

        removeCategory: function (key) {
          this.selectedCategories = this.selectedCategories.filter(function (
            c
          ) {
            return c !== key;
          });
          this.scheduleETA();
        },

        clearCategories: function () {
          this.selectedCategories = [];
          this.scheduleETA();
        },

        selectGroupAll: function (groupName) {
          var metrics = this.metricsForGroup(groupName);
          for (var i = 0; i < metrics.length; i++) {
            if (!this.hasCategory(metrics[i].key)) {
              this.selectedCategories.push(metrics[i].key);
            }
          }
          this.scheduleETA();
        },

        clearGroup: function (groupName) {
          var metrics = this.metricsForGroup(groupName);
          var removeSet = {};
          for (var i = 0; i < metrics.length; i++) {
            removeSet[metrics[i].key] = true;
          }
          this.selectedCategories = this.selectedCategories.filter(function (
            k
          ) {
            return !removeSet[k];
          });
          this.scheduleETA();
        },

        metricsForGroup: function (groupName) {
          for (var i = 0; i < this.groups.length; i++) {
            if (this.groups[i].name === groupName) {
              return this.groups[i].metrics || [];
            }
          }
          return [];
        },

        groupSelectedCount: function (groupName) {
          var metrics = this.metricsForGroup(groupName);
          var count = 0;
          for (var i = 0; i < metrics.length; i++) {
            if (this.hasCategory(metrics[i].key)) count++;
          }
          return count;
        },

        visibleSelectedCategories: function () {
          if (this.showAllSelectedTags) {
            return this.selectedCategories;
          }
          return this.selectedCategories.slice(0, 12);
        },

        openSavePresetModal: function () {
          this.savePresetOpen = true;
          setTimeout(function () {
            var input = document.getElementById("preset-name-input");
            if (input) input.focus();
          }, 25);
        },

        isPresetActive: function (preset) {
          if (!preset || !Array.isArray(preset.categories)) return false;
          if (preset.categories.length !== this.selectedCategories.length) return false;
          var set = {};
          for (var i = 0; i < this.selectedCategories.length; i++) {
            set[this.selectedCategories[i]] = true;
          }
          for (var j = 0; j < preset.categories.length; j++) {
            if (!set[preset.categories[j]]) return false;
          }
          return true;
        },

        filteredMetrics: function (group) {
          var self = this;
          var metrics = (group && group.metrics) || [];
          var q = (this.metricSearch || "").trim().toLowerCase();
          return metrics.filter(function (m) {
            if (self.selectedOnly && !self.hasCategory(m.key)) {
              return false;
            }
            if (!q) return true;
            return (
              (m.key && m.key.toLowerCase().indexOf(q) !== -1) ||
              (m.english_name &&
                m.english_name.toLowerCase().indexOf(q) !== -1) ||
              (m.tooltip && m.tooltip.toLowerCase().indexOf(q) !== -1)
            );
          });
        },

        totalSearchMatches: function () {
          var total = 0;
          for (var i = 0; i < this.groups.length; i++) {
            total += this.filteredMetrics(this.groups[i]).length;
          }
          return total;
        },

        applyPreset: function (preset) {
          if (!preset) return;
          if (Array.isArray(preset.categories)) {
            this.selectedCategories = preset.categories.slice();
          }
          if (preset.currency) {
            this.currency = preset.currency;
          }
          if (Array.isArray(preset.years) && preset.years.length > 0) {
            this.selectedYears = preset.years.slice().sort(function (a, b) {
              return b - a;
            });
          }
          if (!preset.built_in) {
            this.enrichOriginal = Boolean(preset.enrich_original);
            this.includeDerived = Boolean(preset.include_derived);
            this.includeDerivedTouched = true;
          } else {
            this.syncDerivedDefault();
          }
          emitToast("Applied preset: " + (preset.name || "Preset"), "success");
          this.scheduleETA();
        },

        applyPresetFromButton: function (btn) {
          if (!btn || !btn.dataset || !btn.dataset.preset) return;
          try {
            var preset = JSON.parse(btn.dataset.preset);
            this.applyPreset(preset);
          } catch (err) {
            console.error("Invalid preset payload", err);
          }
        },

        setCurrency: function (c) {
          if (this.currency === c) return;
          this.currency = c;
          this.scheduleETA();
        },

        scheduleETA: function () {
          var self = this;
          if (this.etaTimer) {
            clearTimeout(this.etaTimer);
          }
          this.etaTimer = setTimeout(function () {
            self.refreshETA();
          }, 150);
        },

        refreshETA: function () {
          var self = this;
          if (!this.uploadID) return;
          if (this.etaAbort) {
            this.etaAbort.abort();
          }
          this.etaAbort = new AbortController();
          this.etaLoading = true;

          var form = new URLSearchParams();
          form.append("upload_id", this.uploadID);
          form.append("sheet", this.sheet || "");
          form.append("mb_column", this.mbColumn || "");
          form.append("naziv_column", this.nazivColumn || "");
          form.append("currency", this.currency || "EUR");
          form.append("force_fresh", this.forceFresh ? "true" : "false");
          for (var i = 0; i < this.selectedCategories.length; i++) {
            form.append("categories", this.selectedCategories[i]);
          }

          var headers = {
            "Content-Type": "application/x-www-form-urlencoded",
            "HX-Request": "true",
          };
          var csrf = getCSRFToken();
          if (csrf) {
            headers["X-CSRF-Token"] = csrf;
          }

          fetch("/workspace/eta", {
            method: "POST",
            headers: headers,
            body: form.toString(),
            signal: this.etaAbort.signal,
          })
            .then(function (res) {
              if (!res.ok) throw new Error("HTTP " + res.status);
              return res.text();
            })
            .then(function (html) {
              var target = document.getElementById("eta-banner");
              if (target && html) {
                target.outerHTML = html;
              }
            })
            .catch(function (err) {
              if (err && err.name === "AbortError") return;
              console.warn("Failed to refresh ETA", err);
            })
            .finally(function () {
              self.etaLoading = false;
            });
        },
      };
    });

    Alpine.data("jobDashboard", function (scriptId) {
      var cfg = {};
      var el = document.getElementById(scriptId);
      if (el && el.textContent) {
        try {
          cfg = JSON.parse(el.textContent);
        } catch (err) {
          console.error("Failed to parse job dashboard state", err);
        }
      }

      return {
        jobID: cfg.job_id || "",
        status: cfg.status || "queued",
        processed: cfg.processed || 0,
        total: cfg.total || 0,
        uniqueCompanies: cfg.unique_companies || 0,
        success: cfg.success || 0,
        failed: cfg.failed || 0,
        noData: cfg.no_data || 0,
        cacheHits: cfg.cache_hits || 0,
        percent: cfg.percent || 0,
        companiesPerMin: cfg.companies_per_min || 0,
        secondsPerCompany: cfg.seconds_per_company || 0,
        etaSeconds: cfg.eta_seconds !== undefined ? cfg.eta_seconds : -1,
        activeCompanies: Array.isArray(cfg.active_companies)
          ? cfg.active_companies
          : [],
        errorMessage: cfg.error_message || "",
        feed: Array.isArray(cfg.initial_feed) ? cfg.initial_feed : [],
        feedFilter: "all",
        activeTab: "activity",
        userSwitchedTab: false,
        explorerLoaded: false,
        connected: false,
        es: null,
        lastExplorerRefresh: 0,
        explorerTimer: null,

        init: function () {
          if (this.status === "completed") {
            this.activeTab = "explorer";
            this.loadExplorer(true);
          }
          if (this.isLiveStatus(this.status)) {
            this.connectSSE();
          }
        },

        destroy: function () {
          this.disconnectSSE();
          if (this.explorerTimer) {
            clearTimeout(this.explorerTimer);
          }
        },

        isLiveStatus: function (st) {
          return st === "queued" || st === "running" || st === "paused";
        },

        disconnectSSE: function () {
          if (this.es) {
            this.es.close();
            this.es = null;
          }
          this.connected = false;
        },

        connectSSE: function () {
          var self = this;
          this.disconnectSSE();
          if (!this.jobID || typeof EventSource === "undefined") return;

          var url = "/jobs/" + encodeURIComponent(this.jobID) + "/events";
          var es = new EventSource(url);
          this.es = es;

          es.onopen = function () {
            self.connected = true;
          };
          es.onerror = function () {
            self.connected = false;
          };

          es.addEventListener("progress", function (e) {
            self.handleEventData(e.data, "progress");
          });
          es.addEventListener("item_done", function (e) {
            self.handleEventData(e.data, "item_done");
          });
          es.addEventListener("log", function (e) {
            self.handleEventData(e.data, "log");
          });
          es.addEventListener("status", function (e) {
            self.handleEventData(e.data, "status");
          });
        },

        handleEventData: function (raw, eventType) {
          var ev;
          try {
            ev = JSON.parse(raw);
          } catch (err) {
            return;
          }
          var prevStatus = this.status;
          this.applySnapshot(ev);

          if (eventType === "item_done" && ev.item) {
            this.prependFeed({
              kind: "item",
              row_index: ev.item.row_index,
              mb: ev.item.mb,
              naziv: ev.item.resolved_name || ev.item.naziv || ev.item.mb,
              status: ev.item.status,
              from_cache: Boolean(ev.item.from_cache),
              duration_ms: ev.item.duration_ms || 0,
              message: ev.item.error_message || "",
              timestamp: ev.timestamp || "",
            });
            this.maybeRefreshExplorer(false);
          } else if (eventType === "log") {
            this.prependFeed({
              kind: "log",
              level: ev.level || "info",
              message: ev.message || "",
              timestamp: ev.timestamp || "",
            });
          } else if (eventType === "status") {
            if (ev.message) {
              this.prependFeed({
                kind: "log",
                level: ev.status === "failed" ? "error" : "info",
                message: ev.message,
                timestamp: ev.timestamp || "",
              });
            }
            if (prevStatus !== this.status || !this.isLiveStatus(this.status)) {
              this.refreshControls();
            }
            if (!this.isLiveStatus(this.status)) {
              this.disconnectSSE();
              this.syncTopbarActiveState();
              if (this.status === "completed" && prevStatus !== "completed" && !this.userSwitchedTab) {
                this.activeTab = "explorer";
                this.loadExplorer(true);
              } else {
                this.maybeRefreshExplorer(true);
              }
            }
          }
        },

        applySnapshot: function (ev) {
          if (!ev) return;
          if (ev.status) this.status = ev.status;
          if (typeof ev.processed === "number") this.processed = ev.processed;
          if (typeof ev.total === "number" && ev.total > 0)
            this.total = ev.total;
          if (typeof ev.unique_companies === "number" && ev.unique_companies > 0)
            this.uniqueCompanies = ev.unique_companies;
          if (typeof ev.success === "number") this.success = ev.success;
          if (typeof ev.failed === "number") this.failed = ev.failed;
          if (typeof ev.no_data === "number") this.noData = ev.no_data;
          if (typeof ev.cache_hits === "number") this.cacheHits = ev.cache_hits;
          if (typeof ev.percent === "number") this.percent = ev.percent;
          if (typeof ev.companies_per_min === "number")
            this.companiesPerMin = ev.companies_per_min;
          if (typeof ev.seconds_per_company === "number")
            this.secondsPerCompany = ev.seconds_per_company;
          if (typeof ev.eta_seconds === "number")
            this.etaSeconds = ev.eta_seconds;
          if (Array.isArray(ev.active_companies)) {
            this.activeCompanies = ev.active_companies;
          } else if (!this.isLiveStatus(this.status)) {
            this.activeCompanies = [];
          }
          if (this.status === "failed" && ev.message) {
            this.errorMessage = ev.message;
          }
        },

        prependFeed: function (entry) {
          this.feed.unshift(entry);
          if (this.feed.length > 200) {
            this.feed.length = 200;
          }
        },

        refreshControls: function () {
          if (!window.htmx || !this.jobID) return;
          var target = document.getElementById("job-controls");
          if (!target) return;
          htmx.ajax(
            "GET",
            "/jobs/" + encodeURIComponent(this.jobID) + "/controls",
            { target: "#job-controls", swap: "outerHTML" }
          );
        },

        switchTab: function (tab) {
          this.userSwitchedTab = true;
          this.activeTab = tab;
          if (tab === "explorer") {
            this.loadExplorer(true);
          }
        },

        syncTopbarActiveState: function () {
          var badge = document.getElementById("topbar-active-badge");
          var navCount = document.getElementById("nav-history-count");
          var userChip = document.getElementById("topbar-user-chip");
          if (badge && badge.getAttribute("href") === "/jobs/" + this.jobID) {
            var countVal = navCount ? parseInt(navCount.textContent, 10) : 1;
            if (!isNaN(countVal) && countVal > 1) {
              var nextCount = countVal - 1;
              if (navCount) navCount.textContent = String(nextCount);
              var labelSpan = badge.querySelector("span:last-child");
              if (labelSpan) labelSpan.textContent = nextCount + " active";
            } else {
              badge.style.display = "none";
              if (navCount) navCount.style.display = "none";
              if (userChip) userChip.style.display = "inline-flex";
            }
          }
        },

        loadExplorer: function (force) {
          if (!window.htmx || !this.jobID) return;
          if (!force && this.explorerLoaded) return;
          this.explorerLoaded = true;
          this.lastExplorerRefresh = Date.now();
          htmx.ajax(
            "GET",
            "/jobs/" + encodeURIComponent(this.jobID) + "/explorer",
            { target: "#explorer-container", swap: "innerHTML" }
          );
        },

        maybeRefreshExplorer: function (immediate) {
          if (this.activeTab !== "explorer") return;
          var now = Date.now();
          if (immediate) {
            if (this.explorerTimer) {
              clearTimeout(this.explorerTimer);
              this.explorerTimer = null;
            }
            this.loadExplorer(true);
            return;
          }
          if (now - this.lastExplorerRefresh >= 2500) {
            this.loadExplorer(true);
          } else if (!this.explorerTimer) {
            var self = this;
            var wait = 2500 - (now - this.lastExplorerRefresh);
            this.explorerTimer = setTimeout(function () {
              self.explorerTimer = null;
              if (self.activeTab === "explorer") {
                self.loadExplorer(true);
              }
            }, wait);
          }
        },

        formatPercent: function () {
          var p = Number(this.percent || 0);
          if (p < 0) p = 0;
          if (p > 100) p = 100;
          return p.toFixed(1) + "%";
        },

        formatSpeed: function () {
          if (this.companiesPerMin > 0) {
            return (
              this.companiesPerMin.toFixed(1) +
              " co/min (" +
              this.secondsPerCompany.toFixed(1) +
              " s/co)"
            );
          }
          return "Calculating...";
        },

        formatSpeedShort: function () {
          if (this.companiesPerMin > 0) {
            return this.companiesPerMin.toFixed(1) + " co/min";
          }
          return "Estimating…";
        },

        formatETA: function () {
          if (this.status === "completed") return "Done";
          if (this.status === "paused") return "Paused";
          if (this.status === "queued") return "In queue";
          if (
            this.status === "cancelled" ||
            this.status === "failed" ||
            this.status === "interrupted"
          ) {
            return "-";
          }
          var sec = Number(this.etaSeconds);
          if (isNaN(sec) || sec < 0) return "Estimating...";
          if (sec === 0) return "< 1s";
          var h = Math.floor(sec / 3600);
          var m = Math.floor((sec % 3600) / 60);
          var s = Math.floor(sec % 60);
          if (h > 0) return h + "h " + m + "m";
          if (m > 0) return m + "m " + s + "s";
          return s + "s";
        },

        formatTimeShort: function (ts) {
          if (!ts) return "";
          var d = new Date(ts);
          if (isNaN(d.getTime())) return "";
          return d.toLocaleTimeString([], {
            hour: "2-digit",
            minute: "2-digit",
            second: "2-digit",
          });
        },

        statusLabel: function (st) {
          switch (st) {
            case "queued":
              return "Queued";
            case "running":
              return "Running";
            case "paused":
              return "Paused";
            case "interrupted":
              return "Interrupted";
            case "completed":
              return "Completed";
            case "failed":
              return "Failed";
            case "cancelled":
              return "Cancelled";
            case "success":
              return "Success";
            case "no_data":
              return "No Data";
            default:
              return st || "Unknown";
          }
        },

        filteredFeed: function () {
          var f = this.feedFilter || "all";
          if (f === "all") return this.feed;
          return this.feed.filter(function (entry) {
            if (f === "log") return entry.kind === "log";
            return entry.kind === "item" && entry.status === f;
          });
        },

        feedCount: function (kind) {
          if (kind === "all") return this.feed.length;
          var count = 0;
          for (var i = 0; i < this.feed.length; i++) {
            var e = this.feed[i];
            if (kind === "log") {
              if (e.kind === "log") count++;
            } else if (e.kind === "item" && e.status === kind) {
              count++;
            }
          }
          return count;
        },

        meterClass: function () {
          switch (this.status) {
            case "failed":
              return "is-red";
            case "completed":
              return "is-emerald";
            case "paused":
            case "interrupted":
              return "is-amber";
            default:
              return "";
          }
        },

        stageState: function (stage) {
          var st = this.status;
          if (stage === "queued") {
            return st === "queued" ? "active" : "done";
          }
          if (stage === "scraping") {
            if (st === "queued") return "pending";
            if (st === "running") return "active";
            if (st === "paused" || st === "interrupted") return "warning";
            if (st === "failed" || st === "cancelled") return "error";
            if (st === "completed") return "done";
            return "pending";
          }
          if (stage === "ready") {
            if (st === "completed") return "done";
            if (st === "failed") return "error";
            if (st === "cancelled" || st === "interrupted") return "warning";
            return "pending";
          }
          return "pending";
        },

        badgeClass: function (st) {
          switch (st) {
            case "completed":
            case "success":
              return "chip-emerald";
            case "running":
              return "chip-blue is-pulsing";
            case "queued":
              return "chip-neutral is-pulsing";
            case "paused":
            case "interrupted":
            case "no_data":
              return "chip-amber";
            case "failed":
              return "chip-red";
            default:
              return "chip-neutral";
          }
        },
      };
    });

    Alpine.data("lookupPage", function (initialQuery, initialCurrency) {
      var storageKey = "scoring_recent_lookups";
      var loadRecent = function () {
        try {
          var raw = window.localStorage.getItem(storageKey);
          if (!raw) return [];
          var parsed = JSON.parse(raw);
          return Array.isArray(parsed) ? parsed.slice(0, 6) : [];
        } catch (_) {
          return [];
        }
      };
      var saveRecent = function (list) {
        try {
          if (!list || list.length === 0) {
            window.localStorage.removeItem(storageKey);
          } else {
            window.localStorage.setItem(storageKey, JSON.stringify(list));
          }
        } catch (_) {
          // Ignore storage errors
        }
      };

      return {
        query: initialQuery || "",
        currency: initialCurrency || "EUR",
        recentLookups: loadRecent(),
        init: function () {
          if ((this.query || "").trim()) {
            this.recordSearch(this.query, this.currency);
          }
        },
        recordSearch: function (q, curr) {
          var trimmed = (q || "").trim();
          if (!trimmed) return;
          var c = curr || "EUR";
          var key = trimmed.toLowerCase() + "|" + c;
          var next = [{ q: trimmed, currency: c }];
          for (var i = 0; i < this.recentLookups.length; i++) {
            var item = this.recentLookups[i];
            if (!item || !item.q) continue;
            var itemKey = item.q.toLowerCase() + "|" + (item.currency || "EUR");
            if (itemKey !== key) {
              next.push({ q: item.q, currency: item.currency || "EUR" });
            }
            if (next.length >= 6) break;
          }
          this.recentLookups = next;
          saveRecent(next);
        },
        removeRecent: function (idx) {
          this.recentLookups = this.recentLookups.filter(function (_, i) {
            return i !== idx;
          });
          saveRecent(this.recentLookups);
        },
        clearRecent: function () {
          this.recentLookups = [];
          saveRecent([]);
        },
      };
    });

    Alpine.data("lookupView", function () {
      return {
        statementTab: "skraceni",
        metricFilter: "",
        clearFilter: function () {
          this.metricFilter = "";
        },
        matchesMetric: function (key, english) {
          var q = (this.metricFilter || "").trim().toLowerCase();
          if (!q) return true;
          return (
            (key && key.toLowerCase().indexOf(q) !== -1) ||
            (english && english.toLowerCase().indexOf(q) !== -1)
          );
        },
      };
    });
  });
})();

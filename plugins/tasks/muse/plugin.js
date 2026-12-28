const IMAGE_MODELS = ["muse-image"];
const VIDEO_MODELS = ["muse-video", "muse-video-2.0"];
const MODELS = IMAGE_MODELS.concat(VIDEO_MODELS);
const DEFAULT_DURATION = 6;
const MIN_DURATION = 4;
const MAX_DURATION = 30;
const DEFAULT_RESOLUTION = "720p";
const RESOLUTIONS = [DEFAULT_RESOLUTION];
const MAX_IMAGE_COUNT = 1;
const IMAGE_SIZES = ["1:1", "16:9", "9:16", "4:3", "3:4"];
const IMAGE_USAGE_SCHEMA = {
  image_count: {
    type: "number",
    unit: "count",
    description: { en: "Image generation unit price", zh: "图片生成单价" },
  },
};
const VIDEO_USAGE_SCHEMA = {
  seconds: {
    type: "number",
    unit: "second",
    description: { en: "Video generation unit price", zh: "视频生成单价" },
  },
  resolution: {
    enum: RESOLUTIONS,
    description: { en: "Output video resolution", zh: "输出视频分辨率" },
  },
};

export const meta = {
  apiVersion: 1,
  key: "muse",
  name: "Muse",
  icon: "Meta",
  description: {
    en: "Muse image and video generation through the Muse API",
    zh: "通过 Muse API 生成图片和视频",
  },
  version: "1.1.0",
  author: { name: "DanMuNaiZi" },
  models: MODELS,
  fetchMode: "per_task",
  upstreams: ["vendor", "new_api"],
  usageSchema: VIDEO_USAGE_SCHEMA,
  usageExamples: [
    { label: "720p · 6s", facts: { seconds: 6, resolution: DEFAULT_RESOLUTION } },
    { label: "720p · 30s", facts: { seconds: 30, resolution: DEFAULT_RESOLUTION } },
  ],
  usageProfiles: [
    { models: IMAGE_MODELS, schema: IMAGE_USAGE_SCHEMA, examples: [{ label: "1 output", facts: { image_count: 1 } }] },
    {
      models: VIDEO_MODELS,
      schema: VIDEO_USAGE_SCHEMA,
      examples: [
        { label: "720p · 6s", facts: { seconds: 6, resolution: DEFAULT_RESOLUTION } },
        { label: "720p · 30s", facts: { seconds: 30, resolution: DEFAULT_RESOLUTION } },
      ],
    },
  ],
  protocols: [
    { name: "openai_image", models: IMAGE_MODELS },
    { name: "openai_video", models: VIDEO_MODELS },
  ],
};

function trimmed(value) {
  return String(value === undefined || value === null ? "" : value).trim();
}

function imageModel(model) {
  return IMAGE_MODELS.includes(model);
}

function videoModel(model) {
  return VIDEO_MODELS.includes(model);
}

function durationValue(value) {
  if (value === undefined || value === null || trimmed(value) === "") return DEFAULT_DURATION;
  const number = typeof value === "string" ? Number(value) : value;
  if (typeof number !== "number" || !Number.isInteger(number) || number < MIN_DURATION || number > MAX_DURATION)
    throw new Error("seconds must be an integer between 4 and 30");
  return number;
}

function resolutionValue(value) {
  const resolution = trimmed(value).toLowerCase();
  if (!resolution) return DEFAULT_RESOLUTION;
  if (!RESOLUTIONS.includes(resolution)) throw new Error("resolution must be 720p");
  return resolution;
}

function imageCountValue(value) {
  const number = value === undefined || value === null || trimmed(value) === "" ? 1 : typeof value === "string" ? Number(value) : value;
  if (typeof number !== "number" || !Number.isInteger(number) || number !== 1)
    throw new Error("n must be 1 for Muse image generation");
  return number;
}

function imageSizeValue(value) {
  const size = trimmed(value);
  if (!size) return "";
  if (IMAGE_SIZES.includes(size)) return size;
  const match = /^(\d{2,5})\s*[x:]\s*(\d{2,5})$/i.exec(size);
  if (!match) throw new Error("size must be a Muse ratio or width x height");
  const width = Number(match[1]);
  const height = Number(match[2]);
  if (!Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width <= 0 || height <= 0 || width > 4096 || height > 4096)
    throw new Error("size is outside Muse image limits");
  return width + "x" + height;
}

function isImageInput(value) {
  if (value && typeof value === "object" && !Array.isArray(value) && typeof value.__fileRef === "string") return true;
  return typeof value === "string" && /^(https?:\/\/|data:image\/)/i.test(trimmed(value));
}

function imageInputs(req) {
  const values = [];
  const add = function (value) {
    if (Array.isArray(value)) {
      for (const item of value) add(item);
      return;
    }
    if (!isImageInput(value)) throw new Error("image must be an HTTP URL or a data:image URL");
    values.push(value);
  };
  if (req.image !== undefined) add(req.image);
  if (req.images !== undefined) add(req.images);
  return values;
}

function requestValues(req, model) {
  const source = req || {};
  if (!videoModel(model)) throw new Error("model is not a supported Muse video model");
  if (typeof source.prompt !== "string" || !source.prompt.trim()) throw new Error("prompt is required");
  const body = {
    model: model,
    prompt: trimmed(source.prompt),
    duration: durationValue(source.seconds === undefined ? source.duration : source.seconds),
    resolution: resolutionValue(source.resolution),
  };
  const size = trimmed(source.size);
  if (size) body.size = size;
  for (const name of ["video_mode", "aspect_ratio", "extra", "image", "images", "videos", "audios", "files", "image_url", "reference_image"]) {
    if (source[name] !== undefined && source[name] !== null && source[name] !== "") body[name] = source[name];
  }
  if (!body.image && source.input_reference) body.image = source.input_reference;
  return body;
}

function joinURL(baseUrl, path) {
  const base = trimmed(baseUrl).replace(/\/+$/, "");
  const value = trimmed(path);
  if (/^https?:\/\//i.test(value)) return value;
  if (!value) return base;
  return base + (value.startsWith("/") ? value : "/" + value);
}

function mediaURL(ctx, value) {
  return joinURL(ctx.baseUrl, value);
}

function imageEntries(body) {
  const data = body && body.data;
  if (Array.isArray(data)) return data.filter((item) => item && typeof item === "object" && !Array.isArray(item));
  if (data && typeof data === "object" && !Array.isArray(data)) return [data];
  return [];
}

function imagePayloadCount(body) {
  let urlCount = 0;
  let base64Count = 0;
  for (const item of imageEntries(body)) {
    if (trimmed(item.url)) urlCount++;
    if (trimmed(item.b64_json)) base64Count++;
  }
  return Math.max(urlCount, base64Count);
}

function imageUsage(body) {
  const count = imagePayloadCount(body || {});
  if (count === 0) return {};
  if (count > MAX_IMAGE_COUNT) throw new Error("too many output images");
  return { image_count: count };
}

function imageTaskId(body) {
  const created = trimmed(body && body.created);
  return "image-" + (created || Date.now()) + "-" + Math.floor(Math.random() * 1000000000);
}

export function buildSubmitRequest(ctx) {
  const model = ctx.upstreamModel || ctx.model;
  const isImage = imageModel(model);
  const isGateway = ctx.upstream && ctx.upstream.kind === "new_api";
  let body;
  let path;
  if (isImage) {
    body = Object.assign({}, ctx.requestBody || {}, { model: model });
    delete body.response_format;
    path = ctx.action === "image_to_image" ? "/v1/images/edits" : "/v1/images/generations";
  } else {
    body = requestValues(ctx.requestBody || {}, model);
    if (isGateway) {
      body.seconds = body.duration;
      delete body.duration;
    }
    path = "/v1/videos";
  }
  return {
    url: ctx.baseUrl + path,
    method: "POST",
    headers: { Authorization: "Bearer " + ctx.apiKey, "Content-Type": "application/json" },
    body: body,
  };
}

export function parseSubmitResponse(_ctx, resp) {
  const body = resp.body || {};
  if (body.error) {
    const error = body.error;
    const message = error && typeof error === "object" ? error.message : error;
    return {
      taskId: imageTaskId(body),
      taskData: body,
      immediate: { status: "FAILURE", reason: trimmed(message) || "Muse request failed" },
    };
  }
  if (Array.isArray(body.data) || (body.data && typeof body.data === "object")) {
    return {
      taskId: imageTaskId(body),
      taskData: body,
      immediate: { status: "SUCCESS", progress: "100%" },
    };
  }
  const taskId = body.id || body.task_id;
  if (!taskId) throw new Error("task_id is empty");
  return { taskId: String(taskId), taskData: body };
}

export function extractUsage(ctx) {
  const model = ctx.upstreamModel || ctx.model;
  if (imageModel(model)) return { image_count: imageCountValue((ctx.requestBody || {}).n) };
  const request = ctx.requestBody || {};
  return {
    seconds: durationValue(request.seconds === undefined ? request.duration : request.seconds),
    resolution: resolutionValue(request.resolution),
  };
}

export function extractUsageOnSubmit(ctx, body) {
  if (imageModel(ctx.upstreamModel || ctx.model)) return imageUsage(body || {});
  return {};
}

export function extractUsageOnComplete(ctx, _taskResult, body) {
  if (imageModel(ctx && (ctx.upstreamModel || ctx.model))) return imageUsage(body || {});
  const result = body || {};
  const usage = result.usage && typeof result.usage === "object" ? result.usage : {};
  const nested = result.result && typeof result.result === "object" ? result.result : {};
  const seconds = usage.seconds === undefined ? (result.duration === undefined ? nested.duration : result.duration) : usage.seconds;
  const resolution = usage.resolution === undefined ? (result.resolution === undefined ? nested.resolution : result.resolution) : usage.resolution;
  const facts = {};
  const outputSeconds = typeof seconds === "string" ? Number(seconds) : seconds;
  if (typeof outputSeconds === "number" && Number.isFinite(outputSeconds) && outputSeconds > 0 && outputSeconds <= MAX_DURATION)
    facts.seconds = outputSeconds;
  if (RESOLUTIONS.includes(trimmed(resolution).toLowerCase())) facts.resolution = trimmed(resolution).toLowerCase();
  return facts;
}

export function buildQueryRequest(ctx) {
  return {
    url: ctx.baseUrl + "/v1/videos/" + encodeURIComponent(ctx.taskId),
    method: "GET",
    headers: { Authorization: "Bearer " + ctx.apiKey },
  };
}

export function parseTaskResult(ctx, body) {
  const source = body || {};
  const status = trimmed(source.status).toLowerCase();
  const statuses = {
    queued: "QUEUED",
    pending: "QUEUED",
    processing: "IN_PROGRESS",
    running: "IN_PROGRESS",
    in_progress: "IN_PROGRESS",
    completed: "SUCCESS",
    succeeded: "SUCCESS",
    success: "SUCCESS",
    failed: "FAILURE",
    error: "FAILURE",
    cancelled: "FAILURE",
    canceled: "FAILURE",
  };
  const mapped = statuses[status];
  const result = { status: mapped || "UNKNOWN" };
  const progress = Number(source.progress);
  if (Number.isFinite(progress) && progress > 0 && progress < 100) result.progress = progress + "%";
  const nested = source.result && typeof source.result === "object" ? source.result : {};
  const resultURL = nested.url || source.url;
  if (resultURL) result.url = mediaURL(ctx, resultURL);
  if (!mapped) result.reason = "unrecognized status: " + status;
  if (result.status === "FAILURE") {
    const error = source.error;
    result.reason = error && typeof error === "object" && error.message ? error.message : trimmed(error) || "task failed";
  }
  return result;
}

export function listArtifacts(task) {
  return task.status === "SUCCESS" ? [{ key: "video", type: "video" }] : [];
}

export function buildContentRequest(ctx) {
  if (ctx.artifactKey !== "video") throw new Error("artifact_not_found");
  if (ctx.upstream && ctx.upstream.kind === "new_api") {
    return {
      url: ctx.baseUrl + "/v1/videos/" + encodeURIComponent(ctx.upstreamTaskId) + "/content",
      method: ctx.clientRequest.method,
      headers: { Authorization: "Bearer " + ctx.apiKey },
    };
  }
  const data = ctx.data || {};
  const result = data.result && typeof data.result === "object" ? data.result : {};
  const url = result.url || data.url;
  if (!url) throw new Error("artifact_not_found");
  return {
    url: mediaURL(ctx, url),
    method: ctx.clientRequest.method,
    credentialless: true,
  };
}

export const protocols = {
  openai_image: {
    decodeRequest: function (ctx) {
      const model = trimmed(ctx.model);
      const upstreamModel = trimmed(ctx.upstreamModel) || model;
      if (!imageModel(upstreamModel)) throw new Error("model is not a supported Muse image model");
      let req = {};
      if (ctx.body && ctx.body.kind === "json") {
        req = ctx.body.value;
        if (!req || typeof req !== "object" || Array.isArray(req)) throw new Error("JSON object required");
      } else if (ctx.body && ctx.body.kind === "multipart") {
        const fields = ctx.body.fields || {};
        for (const name of Object.keys(fields)) {
          if (fields[name].length > 1) throw new Error(name + " must be provided once");
          req[name] = fields[name][0];
        }
        for (const file of ctx.body.files || []) {
          if (file.field !== "image" && !/^image\[\d*\]$/.test(file.field)) throw new Error("unexpected file field: " + file.field);
          const value = { __fileRef: file.ref, encoding: "dataUrl" };
          if (req.image === undefined) req.image = value;
          else req.images = [].concat(req.images || [], value);
        }
      } else {
        throw new Error("JSON or multipart body required");
      }
      if (req.response_format !== undefined && req.response_format !== "url" && req.response_format !== "b64_json")
        throw new Error("response_format must be url or b64_json");
      const requestBody = {
        model: model,
        prompt: typeof req.prompt === "string" ? trimmed(req.prompt) : "",
        n: imageCountValue(req.n),
      };
      if (!requestBody.prompt) throw new Error("prompt is required");
      const size = imageSizeValue(req.size);
      if (size) requestBody.size = size;
      const aspectRatio = trimmed(req.aspect_ratio);
      if (aspectRatio) requestBody.aspect_ratio = aspectRatio;
      const images = imageInputs(req);
      if (ctx.operation === "edit" && !images.length) throw new Error("image is required");
      if (images.length === 1) requestBody.image = images[0];
      else if (images.length > 1) requestBody.images = images;
      return {
        kind: "submit",
        model: model,
        action: images.length ? "image_to_image" : "text_to_image",
        requestBody: requestBody,
      };
    },
    render: function (_ctx, task) {
      const output = { created: Number(task.created_at || 0), data: [] };
      for (const item of imageEntries(task.data || {})) {
        const url = trimmed(item.url);
        const b64 = trimmed(item.b64_json);
        if (!url && !b64) continue;
        const rendered = {};
        if (url) rendered.url = url;
        if (b64) rendered.b64_json = b64;
        if (trimmed(item.revised_prompt)) rendered.revised_prompt = item.revised_prompt;
        output.data.push(rendered);
      }
      return output;
    },
  },
  openai_video: {
    decodeRequest: function (ctx) {
      if (!ctx.body || (ctx.body.kind !== "json" && ctx.body.kind !== "multipart")) throw new Error("JSON or multipart body required");
      let req;
      if (ctx.body.kind === "json") {
        req = ctx.body.value;
        if (!req || typeof req !== "object" || Array.isArray(req)) throw new Error("JSON object required");
      } else {
        req = {};
        const fields = ctx.body.fields || {};
        for (const name of Object.keys(fields)) {
          if (fields[name].length > 1) throw new Error(name + " must be provided once");
          req[name] = fields[name][0];
        }
        const files = ctx.body.files || [];
        for (const file of files) {
          if (file.field !== "input_reference") throw new Error("unexpected file field: " + file.field);
        }
        if (files.length > 1 || (files.length && req.input_reference)) throw new Error("input_reference must be provided once");
        if (files.length) req.input_reference = { __fileRef: files[0].ref, encoding: "dataUrl" };
      }
      const body = requestValues(req, ctx.upstreamModel || ctx.model);
      const requestBody = Object.assign({}, body, { model: ctx.model, seconds: body.duration });
      delete requestBody.duration;
      return {
        kind: "submit",
        model: ctx.model,
        action: req.input_reference || req.image || req.images ? "image_to_video" : "text_to_video",
        requestBody: requestBody,
      };
    },
    render: function (ctx, task) {
      const statuses = {
        NOT_START: "queued",
        SUBMITTED: "queued",
        QUEUED: "queued",
        IN_PROGRESS: "in_progress",
        SUCCESS: "completed",
        FAILURE: "failed",
      };
      const output = {
        id: task.task_id,
        object: "video",
        model: trimmed(ctx.model || ctx.upstreamModel),
        status: statuses[task.status] || "unknown",
        progress: Number(String(task.progress || "0").replace("%", "")),
        created_at: Number(task.created_at || 0),
      };
      const completedAt = Number(task.finished_at || task.updated_at || 0);
      if (completedAt > 0) output.completed_at = completedAt;
      if (task.status === "FAILURE") output.error = { code: "video_generation_failed", message: task.fail_reason || "The video generation task failed." };
      return output;
    },
  },
};

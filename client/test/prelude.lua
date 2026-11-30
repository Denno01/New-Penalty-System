-- Minimal mock of the CSP Lua API, enough to run nps_online.lua.
SENT, LOGS, EXTRAS, PRESS, DRAWS = {}, {}, {}, {}, 0
SELECT = nil
local function check(cond, msg) if not cond then error(msg, 3) end end

local V = {}
V.__index = V
V.__add = function(a, b) return vec2(a.x + b.x, a.y + b.y) end
V.__sub = function(a, b) return vec2(a.x - b.x, a.y - b.y) end
V.__mul = function(a, b) if type(a) == 'number' then a, b = b, a end return vec2(a.x * b, a.y * b) end
function vec2(x, y)
  check(type(x) == 'number' and type(y) == 'number', 'vec2 needs numbers')
  return setmetatable({ x = x, y = y, __vec2 = true }, V)
end
function rgbm(r, g, b, m)
  for _, v in ipairs({ r, g, b, m }) do check(type(v) == 'number', 'rgbm needs numbers') end
  return { __rgbm = true, r = r, g = g, b = b, m = m }
end
local function isV(v) return type(v) == 'table' and v.__vec2 end
local function isC(v) return type(v) == 'table' and v.__rgbm end

CARS = {}
SIM = { windowWidth = 2560, windowHeight = 1440, carsCount = 0, raceSessionType = 3 }
NAMES, MODELS = {}, {}
function addCar(i, sid, name, model, pos, laps, spline)
  CARS[i] = { isConnected = true, sessionID = sid, racePosition = pos, lapCount = laps, splinePosition = spline,
    isInPitlane = false, speedKmh = 150, bestLapTimeMs = 100000 + pos * 500, lastLapTimeMs = 101000 }
  NAMES[i], MODELS[i] = name, model
  SIM.carsCount = math.max(SIM.carsCount, i + 1)
end

ac = {
  SessionType = { Race = 3, Qualify = 2, Practice = 1 },
  configValues = function(layout) check(type(layout) == 'table', 'layout'); return { token = 'tok' } end,
  getCar = function(i) return CARS[i] end,
  getSim = function() return SIM end,
  getDriverName = function(i) return NAMES[i] end,
  getCarID = function(i) return MODELS[i] end,
  sendChatMessage = function(m) check(type(m) == 'string', 'chat must be string'); SENT[#SENT + 1] = m end,
  onChatMessage = function(cb) CHAT_CB = cb end,
  log = function(m) LOGS[#LOGS + 1] = tostring(m) end,
}
script = {}

ui = {
  Icons = { Settings = 'settings' },
  OnlineExtraFlags = { Tool = 1 },
  pushDWriteFont = function(f) check(type(f) == 'string', 'font') end,
  popDWriteFont = function() end,
  dwriteDrawText = function(t, s, p, c)
    check(type(t) == 'string', 'text must be string, got ' .. type(t))
    check(type(s) == 'number' and s > 0, 'font size')
    check(isV(p), 'text pos must be vec2'); check(isC(c), 'text color must be rgbm')
    DRAWS = DRAWS + 1
  end,
  measureDWriteText = function(t, s) check(type(t) == 'string', 'measure text'); return vec2(#t * s * 0.55, s) end,
  drawRectFilled = function(a, b, c, r)
    check(isV(a) and isV(b), 'rect needs vec2'); check(isC(c), 'rect color'); DRAWS = DRAWS + 1
  end,
  drawRect = function(a, b, c) check(isV(a) and isV(b) and isC(c), 'drawRect args') end,
  drawTriangleFilled = function(a, b, c, col) check(isV(a) and isV(b) and isV(c) and isC(col), 'triangle args') end,
  registerOnlineExtra = function(icon, title, avail, content, close, flags)
    EXTRAS[title] = { avail = avail, content = content }
  end,
  text = function(t) check(type(t) == 'string', 'ui.text needs string') end,
  textColored = function(t, c) check(type(t) == 'string' and isC(c), 'textColored args') end,
  separator = function() end,
  sameLine = function() end,
  button = function(label) check(type(label) == 'string', 'button label')
    if PRESS[label] then PRESS[label] = nil; return true end
    return false
  end,
  checkbox = function(l, v) check(type(v) == 'boolean', 'checkbox value'); return false end,
  slider = function(l, v, a, b, f) check(type(v) == 'number', 'slider value'); return v, false end,
  inputText = function(l, v) check(type(v) == 'string', 'inputText value'); return v end,
  selectable = function(label, sel)
    check(type(label) == 'string', 'selectable label')
    return SELECT ~= nil and label:find(SELECT, 1, true) ~= nil
  end,
}

--[[
  NPS – New Penalty System: CSP online script.

  Loaded automatically on every driver's PC through the server's CSP extra
  options (see README). It does three things:

  1. Reports the game's own pit lane status to the NPS server plugin through
     short chat lines (hidden from everyone):
       @nps <token> hello <version>   when the script starts
       @nps <token> pit 1|0           when the car enters / leaves the pit lane
       @nps <token> st 1|0            heartbeat every 30 s
       @nps <token> do <command>      steward panel buttons
     The server checks every report against its own position and speed data.

  2. Shows the driver UI: race control banner, personal messages (strikes,
     black & white flag), driver panel and a timing tower.

  3. Shows the steward panel to stewards. The server decides who is a
     steward and re-checks every command, so the panel itself grants nothing.

  Server -> script messages are chat lines starting with "#nps " (see
  internal/referee/ui.go for the format). They are hidden from the chat.

  Everything visual runs inside pcall: a UI bug can never stop the pit
  reports, which keep working on their own.
]]

local VERSION = 2
local HEARTBEAT = 30   -- seconds
local MIN_GAP = 0.3    -- seconds between two chat lines (CSP/AC rate limits)

local cfg = ac.configValues({ token = '' })

---------------------------------------------------------------------------
-- League palette
---------------------------------------------------------------------------

local function hex(h, a)
  h = tostring(h or ''):gsub('#', '')
  if #h ~= 6 then return rgbm(0.69, 0.69, 0.69, a or 1) end
  return rgbm(tonumber(h:sub(1, 2), 16) / 255, tonumber(h:sub(3, 4), 16) / 255,
    tonumber(h:sub(5, 6), 16) / 255, a or 1)
end

local C = {
  carbon = hex('111111', 0.92),
  carbonSolid = hex('111111'),
  white = hex('F2F2F2'),
  green = hex('2E7D32'),
  red = hex('C62828'),
  light = hex('D9D9D9'),
  dark = hex('4A4A4A'),
  silver = hex('B0B0B0'),
  black = hex('000000'),
  rowAlt = hex('1A1A1A', 0.92),
  highlight = hex('4A4A4A', 0.95),
}

---------------------------------------------------------------------------
-- Talking to the server
---------------------------------------------------------------------------

local clock = 0
local lastSent = -math.huge
local queued = {}

local function queue(msg)
  queued[#queued + 1] = msg
end

local function flush()
  if #queued == 0 or clock - lastSent < MIN_GAP then return end
  local msg = table.remove(queued, 1)
  ac.sendChatMessage('@nps ' .. cfg.token .. ' ' .. msg)
  lastSent = clock
end

local function command(cmd)
  queue('do ' .. cmd)
end

---------------------------------------------------------------------------
-- State received from the server
---------------------------------------------------------------------------

local S = {}

local function resetState()
  S = {
    me = { strikes = 0, max = 0, pending = {}, time = 0, dsq = false, limit = 0, steward = false },
    tags = {},          -- session id -> badge text
    classes = {},       -- name -> { color = rgbm, order = n }
    classOf = {},       -- car model -> class name
    classCount = 0,
    rc = {},            -- race control banners queue
    msgs = {},          -- personal messages queue
    sd = {},            -- steward: session id -> driver row
    sp = {},            -- steward: penalty id -> decision row
  }
end
resetState()

local function split(s, sep)
  local out, i = {}, 1
  while true do
    local j = s:find(sep, i, true)
    if not j then
      out[#out + 1] = s:sub(i)
      return out
    end
    out[#out + 1] = s:sub(i, j - 1)
    i = j + #sep
  end
end

local function parsePending(s)
  local out = {}
  if s == nil or s == '' then return out end
  for _, item in ipairs(split(s, ';')) do
    local code, lap = item:match('^(%w+):(%d+)$')
    if code then
      local label = 'DRIVE-THROUGH'
      local sg = code:match('^sg(%d+)$')
      if sg then label = sg .. 's STOP & GO' end
      out[#out + 1] = { code = code:upper(), label = label, serveBy = tonumber(lap) }
    end
  end
  return out
end

local handlers = {}

handlers['reset'] = function() resetState() end

handlers['rc'] = function(f)
  table.insert(S.rc, { kind = f[2], car = f[3], driver = f[4] or '', class = f[5] or '',
    decision = f[6] or '', reason = f[7] or '', t = nil })
  if #S.rc > 8 then table.remove(S.rc, 1) end
end

handlers['msg'] = function(f)
  table.insert(S.msgs, { kind = f[2], text = f[3] or '', t = nil })
  if #S.msgs > 5 then table.remove(S.msgs, 1) end
end

handlers['me'] = function(f)
  S.me = {
    strikes = tonumber(f[2]) or 0, max = tonumber(f[3]) or 0, pending = parsePending(f[4]),
    time = tonumber(f[5]) or 0, dsq = f[6] == '1', limit = tonumber(f[7]) or 0, steward = f[8] == '1',
  }
end

handlers['tag'] = function(f)
  local id = tonumber(f[2])
  if id then S.tags[id] = (f[3] ~= '' and f[3]) or nil end
end

handlers['cls'] = function(f)
  local name = f[2] or ''
  if not S.classes[name] then
    S.classCount = S.classCount + 1
    S.classes[name] = { color = hex(f[3]), order = S.classCount }
  end
  for _, m in ipairs(split(f[4] or '', ',')) do
    if m ~= '' then S.classOf[m:lower()] = name end
  end
end

handlers['sd'] = function(f)
  local id = tonumber(f[2])
  if not id then return end
  S.sd[id] = { strikes = tonumber(f[3]) or 0, pending = parsePending(f[4]), time = tonumber(f[5]) or 0,
    dsq = f[6] == '1', inPit = f[7] == '1', script = f[8] == '1' }
end

handlers['sp'] = function(f)
  local id = tonumber(f[2])
  if not id then return end
  S.sp[id] = { id = id, car = tonumber(f[3]), driver = f[4] or '', decision = f[5] or '',
    status = f[6] or '', reason = f[7] or '' }
end

local function handleServerLine(body)
  local f = split(body, '|')
  local h = handlers[f[1]]
  if h then h(f) end
end

ac.onChatMessage(function(message, senderCarIndex)
  if type(message) ~= 'string' then return end
  local head = message:sub(1, 5)
  if head == '#nps ' then
    -- Only trust lines that really come from the server, not a driver
    -- typing "#nps ..." in the chat.
    if senderCarIndex == nil or senderCarIndex < 0 then
      local ok, err = pcall(handleServerLine, message:sub(6))
      if not ok then ac.log('NPS: bad server line: ' .. tostring(err)) end
    end
    return true -- hide
  end
  if head == '@nps ' then return true end
end)

---------------------------------------------------------------------------
-- Pit lane reporting (the part the server depends on)
---------------------------------------------------------------------------

local lastHeartbeat = 0
local helloSent = false
local reportedPit = nil

function script.update(dt)
  clock = clock + dt
  if cfg.token == '' then return end
  local car = ac.getCar(0)
  if not car then return end

  if not helloSent then
    helloSent = true
    queue('hello ' .. VERSION)
  end

  local inPit = car.isInPitlane and true or false
  if inPit ~= reportedPit then
    reportedPit = inPit
    lastHeartbeat = clock
    queue('pit ' .. (inPit and '1' or '0'))
  elseif clock - lastHeartbeat >= HEARTBEAT then
    lastHeartbeat = clock
    queue('st ' .. (inPit and '1' or '0'))
  end

  flush()
end

---------------------------------------------------------------------------
-- Drawing helpers
---------------------------------------------------------------------------

local settings = { tower = true, panel = true, banner = true, scale = 1, towerRows = 20 }

local FONT = 'Segoe UI'
local FONT_BOLD = 'Segoe UI;Weight=Bold'

local function text(str, size, pos, color, bold)
  ui.pushDWriteFont(bold and FONT_BOLD or FONT)
  ui.dwriteDrawText(str, size, pos, color)
  ui.popDWriteFont()
end

local function textWidth(str, size, bold)
  ui.pushDWriteFont(bold and FONT_BOLD or FONT)
  local w = ui.measureDWriteText(str, size).x
  ui.popDWriteFont()
  return w
end

-- fit shortens str with "…" until it fits in width.
local function fit(str, size, width, bold)
  if textWidth(str, size, bold) <= width then return str end
  while #str > 1 and textWidth(str .. '…', size, bold) > width do
    str = str:sub(1, #str - 1)
  end
  return str .. '…'
end

local function rect(x, y, w, h, color, rounding)
  ui.drawRectFilled(vec2(x, y), vec2(x + w, y + h), color, rounding or 0)
end

local function ease(t)
  t = math.max(0, math.min(1, t))
  return 1 - (1 - t) ^ 3
end

-- slide returns 0..1 visibility for something shown for `life` seconds.
local function slide(age, life)
  if age < 0.35 then return ease(age / 0.35) end
  if age > life - 0.35 then return ease((life - age) / 0.35) end
  return 1
end

local function screen()
  local sim = ac.getSim()
  local w, h = sim.windowWidth or 1920, sim.windowHeight or 1080
  return w, h, (h / 1080) * settings.scale
end

local function surname(name)
  name = tostring(name or '')
  local last = name:match('(%S+)%s*$') or name
  return last:upper()
end

local function classOfCar(index)
  local model = (ac.getCarID(index) or ''):lower()
  local name = S.classOf[model]
  if name then return name, S.classes[name] end
  return nil, nil
end

local function chip(x, y, label, color, size, k)
  local w = textWidth(label, size, true) + 10 * k
  rect(x, y, w, size + 6 * k, color, 3 * k)
  text(label, size, vec2(x + 5 * k, y + 2 * k), C.white, true)
  return w
end

---------------------------------------------------------------------------
-- Race control banner (top centre)
---------------------------------------------------------------------------

local RC_LIFE = 7
local rcAccent = { pen = C.red, unserved = C.red, served = C.green, revoked = C.silver, info = C.dark }
local rcLabel = { pen = 'PENALTY', unserved = 'PENALTY', served = 'SERVED', revoked = 'REVOKED', info = 'RACE CONTROL' }

local function drawBanner(W, k)
  local item = S.rc[1]
  if not item then return end
  item.t = item.t or clock
  local age = clock - item.t
  if age > RC_LIFE then
    table.remove(S.rc, 1)
    return
  end
  local vis = slide(age, RC_LIFE)
  local bw, bh = 720 * k, 66 * k
  local x = (W - bw) / 2
  local y = -bh + (bh + 24 * k) * vis

  rect(x, y, bw, bh, C.carbon, 4 * k)
  local accent = rcAccent[item.kind] or C.dark
  rect(x, y, 140 * k, bh, accent, 4 * k)
  rect(x + 136 * k, y, 4 * k, bh, accent)
  text('RACE', 13 * k, vec2(x + 14 * k, y + 12 * k), C.white, true)
  text('CONTROL', 13 * k, vec2(x + 14 * k, y + 30 * k), C.white, true)
  text(rcLabel[item.kind] or '', 11 * k, vec2(x + 14 * k, y + 47 * k), C.light, false)

  local tx = x + 156 * k
  local maxW = bw - 172 * k
  if item.kind == 'info' then
    text(fit(item.decision, 20 * k, maxW, true), 20 * k, vec2(tx, y + 20 * k), C.white, true)
    return
  end
  local cx = tx
  if item.car ~= '-' and item.car ~= '' then
    cx = cx + chip(cx, y + 9 * k, '#' .. item.car, C.dark, 14 * k, k) + 8 * k
  end
  local name = fit(item.driver:upper(), 18 * k, maxW - (cx - tx) - 80 * k, true)
  text(name, 18 * k, vec2(cx, y + 8 * k), C.white, true)
  if item.class ~= '' then
    local cl = S.classes[item.class]
    local nx = cx + textWidth(name, 18 * k, true) + 10 * k
    chip(nx, y + 9 * k, item.class, cl and cl.color or C.dark, 12 * k, k)
  end
  local line2 = item.decision:upper()
  if item.reason ~= '' then line2 = line2 .. '  ·  ' .. item.reason end
  text(fit(line2, 15 * k, maxW, false), 15 * k, vec2(tx, y + 38 * k), C.light, false)
end

---------------------------------------------------------------------------
-- Personal messages (below the banner)
---------------------------------------------------------------------------

local MSG_LIFE = 6
local msgAccent = { warn = C.red, bw = C.white, info = C.dark, ok = C.green }

local function drawBlackWhiteFlag(x, y, s)
  ui.drawTriangleFilled(vec2(x, y), vec2(x + s, y), vec2(x, y + s), C.black)
  ui.drawTriangleFilled(vec2(x + s, y), vec2(x + s, y + s), vec2(x, y + s), C.white)
  ui.drawRect(vec2(x, y), vec2(x + s, y + s), C.silver, 0)
end

local function drawMessage(W, k)
  local item = S.msgs[1]
  if not item then return end
  item.t = item.t or clock
  local age = clock - item.t
  if age > MSG_LIFE then
    table.remove(S.msgs, 1)
    return
  end
  local vis = slide(age, MSG_LIFE)
  local mw, mh = 560 * k, 40 * k
  local x = (W - mw) / 2
  local y = 100 * k
  y = y - (1 - vis) * 20 * k
  rect(x, y, mw, mh, C.carbon, 4 * k)
  rect(x, y, 6 * k, mh, msgAccent[item.kind] or C.dark)
  local tx = x + 18 * k
  if item.kind == 'bw' then
    drawBlackWhiteFlag(tx, y + 8 * k, 24 * k)
    tx = tx + 34 * k
  end
  text(fit(item.text, 15 * k, mw - (tx - x) - 12 * k, true), 15 * k, vec2(tx, y + 10 * k), C.white, true)
end

---------------------------------------------------------------------------
-- Driver panel (bottom left)
---------------------------------------------------------------------------

local function drawPanel(W, H, k)
  local car = ac.getCar(0)
  if not car then return end
  local me = S.me
  local inPitLimit = car.isInPitlane and me.limit > 0
  local show = me.strikes > 0 or #me.pending > 0 or me.time > 0 or me.dsq or inPitLimit
  if not show then return end

  local pw = 300 * k
  local rows = {}
  if me.dsq then
    rows[#rows + 1] = 'dsq'
  else
    if me.max > 0 and me.strikes > 0 then rows[#rows + 1] = 'strikes' end
    for _, p in ipairs(me.pending) do rows[#rows + 1] = p end
    if me.time > 0 then rows[#rows + 1] = 'time' end
  end
  if inPitLimit then rows[#rows + 1] = 'pit' end

  local rowH = 44 * k
  local ph = 26 * k + #rows * rowH
  local x, y = 24 * k, H - ph - 140 * k
  rect(x, y, pw, ph, C.carbon, 4 * k)
  rect(x, y, pw, 22 * k, C.carbonSolid, 4 * k)
  text('NPS · RACE CONTROL', 11 * k, vec2(x + 10 * k, y + 4 * k), C.silver, true)

  local ry = y + 26 * k
  for _, row in ipairs(rows) do
    if row == 'dsq' then
      rect(x, ry, pw, rowH - 4 * k, C.red)
      text('DISQUALIFIED', 20 * k, vec2(x + 12 * k, ry + 8 * k), C.white, true)
    elseif row == 'strikes' then
      text('TRACK LIMITS', 12 * k, vec2(x + 12 * k, ry + 4 * k), C.silver, true)
      local s = 14 * k
      for i = 1, me.max do
        local px = x + 12 * k + (i - 1) * (s + 6 * k)
        if i <= me.strikes then
          rect(px, ry + 22 * k, s, s, C.red, 2 * k)
        else
          ui.drawRect(vec2(px, ry + 22 * k), vec2(px + s, ry + 22 * k + s), C.dark, 2 * k, 1.5 * k)
        end
      end
      local label = me.strikes .. '/' .. me.max
      local lx = x + pw - 12 * k - textWidth(label, 18 * k, true)
      text(label, 18 * k, vec2(lx, ry + 12 * k), C.white, true)
      if me.strikes == me.max - 1 then
        -- one more and it's a penalty: show the black & white flag
        drawBlackWhiteFlag(lx - 28 * k, ry + 12 * k, 20 * k)
      end
    elseif row == 'time' then
      text('TIME PENALTY', 12 * k, vec2(x + 12 * k, ry + 4 * k), C.silver, true)
      text('+' .. me.time .. 's', 20 * k, vec2(x + 12 * k, ry + 18 * k), C.white, true)
    elseif row == 'pit' then
      local speed = car.speedKmh or 0
      local over = speed > me.limit + 0.5
      rect(x, ry, pw, rowH - 4 * k, over and C.red or C.dark)
      text('PIT LIMIT', 12 * k, vec2(x + 12 * k, ry + 4 * k), C.light, true)
      text(string.format('%.0f km/h', me.limit), 18 * k, vec2(x + 12 * k, ry + 18 * k), C.white, true)
      local sp = string.format('%.0f', speed)
      text(sp, 26 * k, vec2(x + pw - 14 * k - textWidth(sp, 26 * k, true), ry + 6 * k), C.white, true)
    else
      -- a pending drive-through / stop-and-go
      rect(x, ry, 4 * k, rowH - 4 * k, C.red)
      text(row.label, 16 * k, vec2(x + 12 * k, ry + 2 * k), C.white, true)
      local left = row.serveBy - (car.lapCount or 0)
      local info
      if left > 1 then
        info = 'Serve within ' .. left .. ' laps'
      elseif left == 1 then
        info = 'Serve this lap or next'
      else
        info = 'LAST LAP TO SERVE'
      end
      text(info, 13 * k, vec2(x + 12 * k, ry + 22 * k), left <= 0 and C.red or C.light, left <= 0)
    end
    ry = ry + rowH
  end
end

---------------------------------------------------------------------------
-- Timing tower (top left)
---------------------------------------------------------------------------

local function isRace()
  local sim = ac.getSim()
  if ac.SessionType and sim.raceSessionType ~= nil then
    return sim.raceSessionType == ac.SessionType.Race
  end
  return true
end

local function lapTimeText(ms)
  if not ms or ms <= 0 then return '' end
  local m = math.floor(ms / 60000)
  local s = (ms - m * 60000) / 1000
  return string.format('%d:%06.3f', m, s)
end

local function collectCars()
  local sim = ac.getSim()
  local cars = {}
  for i = 0, (sim.carsCount or 1) - 1 do
    local c = ac.getCar(i)
    if c and c.isConnected then
      local className, cl = classOfCar(i)
      cars[#cars + 1] = {
        index = i, car = c, name = ac.getDriverName(i) or '', className = className, class = cl,
        progress = (c.lapCount or 0) + (c.splinePosition or 0),
      }
    end
  end
  if isRace() then
    table.sort(cars, function(a, b)
      local pa, pb = a.car.racePosition or 999, b.car.racePosition or 999
      if pa ~= pb then return pa < pb end
      return a.progress > b.progress
    end)
  else
    table.sort(cars, function(a, b)
      local ta, tb = a.car.bestLapTimeMs or 0, b.car.bestLapTimeMs or 0
      if ta <= 0 then ta = math.huge end
      if tb <= 0 then tb = math.huge end
      return ta < tb
    end)
  end
  return cars
end

local function gapText(row, leader, race)
  if row == leader then
    if race then return 'LEADER' end
    return lapTimeText(row.car.bestLapTimeMs)
  end
  if not race then
    local a, b = row.car.bestLapTimeMs or 0, leader.car.bestLapTimeMs or 0
    if a <= 0 or b <= 0 then return '' end
    return string.format('+%.3f', (a - b) / 1000)
  end
  local diff = leader.progress - row.progress
  if diff >= 1 then
    local laps = math.floor(diff)
    return '+' .. laps .. (laps == 1 and ' LAP' or ' LAPS')
  end
  local ref = leader.car.bestLapTimeMs or 0
  if ref <= 0 then ref = leader.car.lastLapTimeMs or 0 end
  if ref <= 0 then return '' end
  return string.format('+%.1f', diff * ref / 1000)
end

local function drawTower(W, H, k)
  local cars = collectCars()
  if #cars == 0 then return end
  local race = isRace()
  local multi = S.classCount > 1

  -- class positions and class leaders
  local classLeader, classPos, counter = {}, {}, {}
  for _, row in ipairs(cars) do
    local key = row.className or '-'
    counter[key] = (counter[key] or 0) + 1
    classPos[row.index] = counter[key]
    if not classLeader[key] then classLeader[key] = row end
  end

  -- rows to show: top N, plus the player if further down
  local maxRows = settings.towerRows
  local shown, meShown = {}, false
  for i, row in ipairs(cars) do
    if i <= maxRows then
      shown[#shown + 1] = { pos = i, row = row }
      if row.index == 0 then meShown = true end
    end
  end
  if not meShown then
    for i, row in ipairs(cars) do
      if row.index == 0 then shown[#shown + 1] = { pos = i, row = row, gapBefore = true } end
    end
  end

  local tw, rh = 330 * k, 24 * k
  local x, y = 24 * k, 120 * k
  rect(x, y, tw, 28 * k, C.carbonSolid, 4 * k)
  text('NPS', 13 * k, vec2(x + 10 * k, y + 6 * k), C.white, true)
  local session = race and 'RACE' or 'BEST LAPS'
  text(session, 12 * k, vec2(x + tw - 10 * k - textWidth(session, 12 * k, true), y + 7 * k), C.silver, true)
  y = y + 30 * k

  for n, item in ipairs(shown) do
    if item.gapBefore then y = y + 6 * k end
    local row, c = item.row, item.row.car
    local isMe = row.index == 0
    rect(x, y, tw, rh - 2 * k, isMe and C.highlight or ((n % 2 == 0) and C.rowAlt or C.carbon))
    -- position
    text(tostring(item.pos), 14 * k, vec2(x + 8 * k, y + 3 * k), C.white, true)
    -- class colour bar and class position
    local cx = x + 34 * k
    if row.class then
      rect(cx, y + 3 * k, 4 * k, rh - 8 * k, row.class.color)
      if multi then
        text(tostring(classPos[row.index]), 11 * k, vec2(cx + 8 * k, y + 5 * k), C.silver, true)
      end
    end
    -- name
    local nx = cx + (multi and 28 or 12) * k
    local name = fit(surname(row.name), 14 * k, 120 * k, true)
    text(name, 14 * k, vec2(nx, y + 3 * k), isMe and C.white or C.light, true)
    -- right side: pit, penalty badge, gap
    local rx = x + tw - 8 * k
    local gap = gapText(row, classLeader[row.className or '-'], race)
    if gap ~= '' then
      rx = rx - textWidth(gap, 13 * k, false)
      text(gap, 13 * k, vec2(rx, y + 4 * k), C.light, false)
      rx = rx - 8 * k
    end
    local tag = S.tags[c.sessionID or -1]
    if tag then
      local w = textWidth(tag, 11 * k, true) + 10 * k
      rx = rx - w
      chip(rx, y + 3 * k, tag, tag == 'DSQ' and C.black or C.red, 11 * k, k)
      rx = rx - 6 * k
    end
    if c.isInPitlane then
      local w = textWidth('PIT', 11 * k, true) + 10 * k
      rx = rx - w
      chip(rx, y + 3 * k, 'PIT', C.dark, 11 * k, k)
    end
    y = y + rh
  end
end

---------------------------------------------------------------------------
-- Main draw
---------------------------------------------------------------------------

local uiError = nil

local function drawAll()
  local W, H, k = screen()
  if settings.tower then drawTower(W, H, k) end
  if settings.panel then drawPanel(W, H, k) end
  if settings.banner then
    drawBanner(W, k)
    drawMessage(W, k)
  end
end

function script.drawUI()
  local ok, err = pcall(drawAll)
  if not ok and err ~= uiError then
    uiError = err
    ac.log('NPS UI error: ' .. tostring(err))
  end
end

---------------------------------------------------------------------------
-- Driver settings (online extras menu)
---------------------------------------------------------------------------

local function settingsWindow()
  if ui.checkbox('Timing tower', settings.tower) then settings.tower = not settings.tower end
  if ui.checkbox('Driver panel', settings.panel) then settings.panel = not settings.panel end
  if ui.checkbox('Race control messages', settings.banner) then settings.banner = not settings.banner end
  local v = ui.slider('##npsScale', settings.scale, 0.7, 1.5, 'Size: %.2f')
  if v then settings.scale = v end
  local r = ui.slider('##npsRows', settings.towerRows, 5, 40, 'Tower rows: %.0f')
  if r then settings.towerRows = math.floor(r + 0.5) end
end

---------------------------------------------------------------------------
-- Steward panel (online extras menu, stewards only)
---------------------------------------------------------------------------

local SP = { tab = 'drivers', selected = nil, reason = '', confirm = nil, kmh = '80' }

local actions = {
  { label = 'Warning', spec = 'warn' },
  { label = '+5s', spec = '5s' },
  { label = '+10s', spec = '10s' },
  { label = 'Drive-through', spec = 'dt' },
  { label = 'Stop & go 10s', spec = 'sg10' },
}

local function driverName(sessionID)
  local sim = ac.getSim()
  for i = 0, (sim.carsCount or 1) - 1 do
    local c = ac.getCar(i)
    if c and c.sessionID == sessionID then return ac.getDriverName(i) or ('Car ' .. sessionID) end
  end
  return 'Car ' .. tostring(sessionID)
end

local function confirmBox()
  local cf = SP.confirm
  if not cf then return false end
  ui.textColored(cf.title, C.red)
  if ui.button('Confirm', vec2(110, 0)) then
    command(cf.cmd)
    SP.confirm = nil
  end
  ui.sameLine()
  if ui.button('Cancel', vec2(110, 0)) then SP.confirm = nil end
  ui.separator()
  return true
end

local function pendingText(list)
  local parts = {}
  for _, p in ipairs(list) do parts[#parts + 1] = p.code .. '@L' .. p.serveBy end
  return table.concat(parts, ' ')
end

local function stewardDrivers()
  local ids = {}
  for id in pairs(S.sd) do ids[#ids + 1] = id end
  table.sort(ids)
  ui.text('Car  Driver                Strikes  Pending        Time  Pit  Script')
  ui.separator()
  for _, id in ipairs(ids) do
    local d = S.sd[id]
    local label = string.format('#%-3d %-20s  %d/%d     %-13s  %-4s  %-3s  %s', id, driverName(id):sub(1, 20),
      d.strikes, S.me.max, pendingText(d.pending), d.dsq and 'DSQ' or (d.time > 0 and ('+' .. d.time) or ''),
      d.inPit and 'PIT' or '', d.script and 'ok' or 'NO')
    if ui.selectable(label, SP.selected == id) then SP.selected = id end
  end
  ui.separator()
  if not SP.selected or not S.sd[SP.selected] then
    ui.text('Select a driver to give a decision.')
    return
  end
  local id = SP.selected
  local name = driverName(id)
  ui.text('Decision for #' .. id .. ' ' .. name)
  SP.reason = ui.inputText('Reason', SP.reason) or SP.reason
  for i, a in ipairs(actions) do
    if i > 1 then ui.sameLine() end
    if ui.button(a.label) then
      local reason = SP.reason ~= '' and (' ' .. SP.reason) or ''
      SP.confirm = { title = a.label .. ' for ' .. name .. '?', cmd = 'pen ' .. id .. ' ' .. a.spec .. reason }
    end
  end
  if ui.button('Strike -1') then
    local n = math.max(0, S.sd[id].strikes - 1)
    SP.confirm = { title = 'Set ' .. name .. ' to ' .. n .. ' strikes?', cmd = 'strikes ' .. id .. ' ' .. n }
  end
  ui.sameLine()
  if ui.button('Reset strikes') then
    SP.confirm = { title = 'Reset ' .. name .. "'s strikes?", cmd = 'strikes ' .. id .. ' 0' }
  end
end

local function stewardDecisions()
  local ids = {}
  for id in pairs(S.sp) do ids[#ids + 1] = id end
  table.sort(ids, function(a, b) return a > b end)
  if #ids == 0 then
    ui.text('No decisions this session.')
    return
  end
  for _, id in ipairs(ids) do
    local p = S.sp[id]
    local color = (p.status == 'revoked' and C.silver) or (p.status == 'pending' and C.red)
      or (p.status == 'served' and C.green) or C.white
    ui.textColored(string.format('#%d  %s  —  %s  [%s]', p.id, p.driver, p.decision, p.status), color)
    if p.reason ~= '' then ui.text('     ' .. p.reason) end
    if p.status ~= 'revoked' and p.status ~= 'unserved' then
      ui.sameLine()
      if ui.button('Revoke##' .. id) then
        SP.confirm = { title = 'Revoke #' .. id .. ' (' .. p.decision .. ' for ' .. p.driver .. ')?', cmd = 'revoke ' .. id }
      end
    end
  end
end

local function stewardTrack()
  if S.me.limit > 0 then
    ui.text(string.format('Pit lane speed limit: %.0f km/h', S.me.limit))
  else
    ui.text('Pit lane speed limit: OFF')
  end
  if ui.button('Limit off') then SP.confirm = { title = 'Turn the pit speed limit OFF for this track?', cmd = 'limit off' } end
  ui.sameLine()
  if ui.button('Limit on') then SP.confirm = { title = 'Turn the pit speed limit ON for this track?', cmd = 'limit on' } end
  SP.kmh = ui.inputText('km/h', SP.kmh) or SP.kmh
  ui.sameLine()
  if ui.button('Set limit') and tonumber(SP.kmh) then
    SP.confirm = { title = 'Set the pit speed limit to ' .. SP.kmh .. ' km/h?', cmd = 'limit ' .. SP.kmh }
  end
  ui.separator()
  if ui.button('Toggle PIT IN / PIT OUT messages') then command('pit test') end
end

local function stewardWindow()
  if not S.me.steward then
    ui.text('Steward access only.')
    return
  end
  if confirmBox() then return end
  if ui.button('Drivers') then SP.tab = 'drivers' end
  ui.sameLine()
  if ui.button('Decisions') then SP.tab = 'decisions' end
  ui.sameLine()
  if ui.button('Track') then SP.tab = 'track' end
  ui.separator()
  if SP.tab == 'drivers' then
    stewardDrivers()
  elseif SP.tab == 'decisions' then
    stewardDecisions()
  else
    stewardTrack()
  end
end

local function safe(fn)
  return function()
    local ok, err = pcall(fn)
    if not ok then ui.text('NPS error: ' .. tostring(err)) end
  end
end

if ui.registerOnlineExtra then
  local flags = ui.OnlineExtraFlags and ui.OnlineExtraFlags.Tool or nil
  local icon = ui.Icons and ui.Icons.Settings or nil
  ui.registerOnlineExtra(icon, 'NPS settings', nil, safe(settingsWindow), nil, flags)
  ui.registerOnlineExtra(icon, 'NPS race control', function() return S.me.steward end, safe(stewardWindow), nil, flags)
end

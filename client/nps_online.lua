--[[
  NPS – New Penalty System: CSP online script.

  Loaded automatically on every driver's PC through the server's CSP extra
  options (see README). It reports the game's own pit lane status to the NPS
  server plugin through short chat lines, which the server hides from other
  players:

    @nps <token> hello <version>   when the script starts
    @nps <token> pit 1|0           when the car enters / leaves the pit lane
    @nps <token> st 1|0            heartbeat every 30 s with the current status

  The server never trusts these blindly: it checks them against the car
  positions and speeds it receives from acServer.
]]

local VERSION = 1
local HEARTBEAT = 30   -- seconds
local MIN_GAP = 0.3    -- seconds between two chat lines (CSP/AC rate limits)

local cfg = ac.configValues({ token = '' })

local clock = 0
local lastSent = -math.huge
local lastHeartbeat = 0
local helloSent = false
local reportedPit = nil  -- what the server was last told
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

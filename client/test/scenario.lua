local function assertSent(s)
  for _, m in ipairs(SENT) do if m == s then return end end
  error('expected to send ' .. s .. '\nsent:\n' .. table.concat(SENT, '\n'))
end
local function noErrors()
  for _, l in ipairs(LOGS) do if l:find('error') then error('script logged: ' .. l) end end
end
local function frames(n, dt)
  for _ = 1, n do script.update(dt or 0.05); script.drawUI() end
end
local function server(line, sender)
  local hidden = CHAT_CB(line, sender == nil and -1 or sender, 0)
  assert(hidden == true, 'NPS line not hidden: ' .. line)
end

addCar(0, 1, 'Mario Rossi', 'ks_ferrari_488_gt3', 3, 5, 0.40)
addCar(1, 2, 'Luca Bianchi', 'ks_ferrari_488_gt3', 1, 6, 0.10)
addCar(2, 7, 'Giulia Verdi', 'lmp2_oreca07', 2, 5, 0.90)
addCar(3, 9, 'Steward Uno', 'lmp2_oreca07', 4, 4, 0.20)

-- 1. hello and the first pit report
frames(20)
assertSent('@nps tok hello 2')
assertSent('@nps tok pit 0')

-- 2. server data
server('#nps reset')
server('#nps cls|GT3|C62828|ks_ferrari_488_gt3,bmw_m4_gt3')
server('#nps cls|LMP2|2E7D32|lmp2_oreca07')
server('#nps me|2|3|dt:8;sg10:9|5|0|80|0')
server('#nps tag|1|+5s DT SG10')
server('#nps tag|7|DSQ')
server('#nps rc|pen|1|Mario Rossi|GT3|drive-through|Pit lane speeding (95 km/h, limit 80)')
server('#nps rc|info|-|||Pit lane speed limit: 60 km/h|')
server('#nps msg|bw|BLACK & WHITE FLAG - track limits 2/3. Next one = 5s time penalty.')
server('#nps msg|warn|Serve your drive-through by the end of lap 8 or it becomes +30s.')
server('#nps bogus|x')     -- unknown lines are ignored
server('#nps me|broken')   -- malformed lines don't crash
frames(400) -- 20 s: banners and messages run through their whole life
noErrors()
assert(DRAWS > 1000, 'nothing drawn? ' .. DRAWS)

-- 3. a driver can't fake server lines
server('#nps me|0|3||0|0|80|1', 3)
assert(EXTRAS['NPS race control'].avail() == false, 'driver spoofed steward access')

-- 4. pit lane: report and limiter display, also when over the limit
CARS[0].isInPitlane = true
CARS[0].speedKmh = 92
frames(10)
assertSent('@nps tok pit 1')
noErrors()

-- 5. heartbeat
frames(700) -- 35 s
assertSent('@nps tok st 1')

-- 6. settings window draws
EXTRAS['NPS settings'].content()

-- 7. steward panel
server('#nps me|0|3||0|0|80|1')
assert(EXTRAS['NPS race control'].avail() == true, 'steward panel not available')
server('#nps sd|2|1||5|0|0|1')
server('#nps sd|1|2|dt:8|0|0|1|1')
server('#nps sp|1|2|Luca Bianchi|5s time penalty|applied|Unsafe rejoin')
server('#nps sp|2|1|Mario Rossi|drive-through|pending|Pit lane speeding')
local panel = EXTRAS['NPS race control'].content
panel()
SELECT = '#2 '
panel()
SELECT = nil
PRESS['+5s'] = true
panel()        -- asks for confirmation
local before = #SENT
panel()        -- still only asking
assert(#SENT == before, 'command sent without confirmation')
PRESS['Confirm'] = true
panel()
frames(10)
assertSent('@nps tok do pen 2 5s')
-- decisions tab and revoke
PRESS['Decisions'] = true; panel()
PRESS['Revoke##2'] = true; panel()
PRESS['Confirm'] = true; panel()
frames(10)
assertSent('@nps tok do revoke 2')
-- track tab
PRESS['Track'] = true; panel()
PRESS['Limit off'] = true; panel()
PRESS['Confirm'] = true; panel()
frames(10)
assertSent('@nps tok do limit off')

-- 8. qualifying: tower sorts by best lap
SIM.raceSessionType = 2
frames(20)
noErrors()

-- 9. reset clears data
server('#nps reset')
assert(EXTRAS['NPS race control'].avail() == false, 'reset did not clear steward flag')
frames(5)
noErrors()
print('scenario passed; chat lines sent: ' .. #SENT .. ', draw calls: ' .. DRAWS)

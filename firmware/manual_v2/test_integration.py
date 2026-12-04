import importlib.util
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('manual_patch', ROOT / 'integrate_generated.py')
patch = importlib.util.module_from_spec(spec)
spec.loader.exec_module(patch)
BASE = '''#include "UGVDockPx4ModeGate.h"
void model_step() {
 bool stateOk=true,armedOk=true,commandValid=false,newV2=true,px4DockRetentionAllowed=true,rtb_controller_enable_e=true;
 float yawRateTemp=0;
 commandValid = ((model_DW.lastFlags & 1U) != 0U);
 model_B.PFDockSpeedSelector=0;
 // MATLAB Function: '<S3>/NUC CA Arbitration'
 caSpeed=model_B.PFDockSpeedSelector;
 // Logic: '<Root>/Controller_Enable_Manual_Gate'
 if (((model_DW.owner && newV2 && px4DockRetentionAllowed) || ((!model_DW.owner) && rtb_controller_enable_e && px4ModeStatus.auto_mission)) && (model_B.sinphi != 0.0)) {
  enabled=true; model_B.delta_sat=3; model_B.Fx_sat=4;
 } else {model_B.delta_sat=0; model_B.Fx_sat=0;}
 // Switch: '<S12>/Switch' incorporates:
 //   Saturate: '<S19>/Saturation'
 if (model_B.sinphi > model_P.Switch_Threshold_p) {
  model_B.PFDockSpeedSelector = model_B.delta_sat;
 } else {model_B.PFDockSpeedSelector = .4f;}
 // End of Switch: '<S12>/Switch'
 // Switch: '<S12>/Switch1' incorporates:
 //   Saturate: '<S19>/Saturation1'
 if (model_B.sinphi > model_P.Switch1_Threshold) {
  model_B.maxDelta = model_B.Fx_sat;
 } else {model_B.maxDelta = .6f;}
 // End of Switch: '<S12>/Switch1'
 model_B.Switch_h=ch5Permit ? 1 : 0;
 // Switch: '<Root>/UGV M1 Neutral Gate' incorporates:
 //   Logic: '<Root>/UGV Output Permission'
 bool tmp=(!(model_B.PFDockSpeedSelector >= 0) || !(model_B.maxDelta >= 0) || !(model_B.Switch_h != 0.0));
 outputPermitted=!tmp;
 if (tmp) {model_B.PFDockSpeedSelector=0;model_B.maxDelta=0;}
 (void)commandValid;
}
void model_terminate() {
  ugv_dock_px4_mode_gate_terminate();
}
'''

class SourceIntegration(unittest.TestCase):
 def test_unknown_model_and_duplicate_integration_rejected(self):
  with self.assertRaises(ValueError):patch.integrate('void unrelated(){}')
  generated=patch.integrate(BASE)
  with self.assertRaises(ValueError):patch.integrate(generated)
  for anchor in ['Switch_Threshold_p', 'Switch1_Threshold', "// Switch: '<Root>/UGV M1 Neutral Gate'", 'model_B.Switch_h != 0.0', 'ugv_dock_px4_mode_gate_terminate();']:
   with self.subTest(anchor=anchor), self.assertRaises(ValueError):
    patch.integrate(BASE.replace(anchor, 'unreviewed'))
  self.assertIn('NUC CA Arbitration',generated)
  self.assertIn('UGVManualV2.cpp',patch.integrate_cmake('UGVDockPx4ModeGate.cpp'))

 def test_generated_control_gate_and_outputs_compile_and_run(self):
  generated=patch.integrate(BASE)
  prefix='''
#include <cassert>
struct {bool owner=false;unsigned lastFlags=0;} model_DW;
struct {float PFDockSpeedSelector=0,Switch_h=0,sinphi=0,delta_sat=0,Fx_sat=0,maxDelta=0;} model_B;
struct {float Switch_Threshold_p=.5f,Switch1_Threshold=.5f;} model_P;
struct {bool fresh=true,failsafe=false,manual=false,auto_loiter=false,auto_mission=false;} px4ModeStatus;
namespace ansl {struct ManualOut{float speed,heading;bool owner,enable;};}
ansl::ManualOut testOut{0,0,false,false};
bool enabled=false,rcOn=false,ch5Permit=false,outputPermitted=false,modeAllowed=false;
float caSpeed=0;
unsigned manualTerminated=0,dockTerminated=0;
void ugv_manual_v2_capture(bool,float,bool){}
ansl::ManualOut ugv_manual_v2_step(bool,bool allowed,bool healthy){modeAllowed=allowed && healthy;return testOut;}
bool ugv_manual_v2_rc_on(){return rcOn;}
void ugv_manual_v2_terminate(){++manualTerminated;}
void ugv_dock_px4_mode_gate_terminate(){++dockTerminated;}
'''
  suffix='''
int main(){
 // Keyboard with RC off reaches CA and both controller output branches without sinphi.
 px4ModeStatus.manual=true;testOut={.1f,0,true,true};model_step();assert(enabled);
 assert(caSpeed==.1f && model_B.PFDockSpeedSelector==3 && model_B.maxDelta==4 && outputPermitted && modeAllowed);
 // Input stop retains owner and routes neutral controller outputs, without RC fallback.
 enabled=false;testOut.enable=false;model_step();assert(!enabled);
 assert(model_B.PFDockSpeedSelector==0 && model_B.maxDelta==0);
 // RC ON in native MANUAL overrides even an old/high RC selector and stale Web owner.
 enabled=false;rcOn=true;ch5Permit=true;model_B.sinphi=1;testOut.enable=true;model_step();assert(!enabled);
 assert(model_B.PFDockSpeedSelector==.4f && model_B.maxDelta==.6f);
 ch5Permit=false;model_step();assert(model_B.PFDockSpeedSelector==0 && model_B.maxDelta==0 && !outputPermitted);
 // Expired/revoked Web authority cannot fall back to old PF/Dock or stale RC selector.
 rcOn=false;ch5Permit=true;testOut.owner=false;model_DW.owner=true;model_B.sinphi=1;enabled=false;
 model_step();assert(!enabled);assert(model_B.PFDockSpeedSelector==0 && model_B.maxDelta==0 && !outputPermitted);
 model_DW.owner=false;
 // Native waypoint control and output selection do not require sinphi/RC Mission position.
 enabled=false;rcOn=false;model_B.sinphi=0;testOut.owner=false;px4ModeStatus.manual=false;px4ModeStatus.auto_mission=true;
 model_step();assert(enabled);assert(model_B.PFDockSpeedSelector==3 && model_B.maxDelta==4 && !modeAllowed);
 // The legacy Dock selector and downstream CH5 gate remain effective.
 px4ModeStatus.auto_mission=false;model_DW.owner=true;model_B.sinphi=1;
 enabled=false;model_step();assert(enabled);assert(model_B.PFDockSpeedSelector==3 && model_B.maxDelta==4);
 ch5Permit=false;model_step();assert(model_B.PFDockSpeedSelector==0 && model_B.maxDelta==0);
 model_terminate();assert(manualTerminated==1 && dockTerminated==1);
}
'''
  with tempfile.TemporaryDirectory(prefix='ansl-manual-source-') as directory:
   d=Path(directory)
   (d/'UGVDockPx4ModeGate.h').write_text('')
   (d/'UGVManualV2.h').write_text('')
   cpp=d/'model.cpp';cpp.write_text(prefix+generated+suffix)
   subprocess.run(['g++','-std=c++14','-Wall','-Wextra','-Werror',str(cpp),'-o',str(d/'model-test')],check=True)
   subprocess.run([str(d/'model-test')],check=True)

if __name__=='__main__':unittest.main()
